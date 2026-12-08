package task

import (
	"encoding/binary"
	"hash/crc32"
	"math"
)

const (
	lpcMaxRiceK         = 31
	lpcPackedOverhead   = 4
	lpcMaxTemplateOrder = 16
	lpcMaxLPCOrder      = 8
	int32Max            = 1<<31 - 1
	int32Min            = -1 << 31
)

type packLimits struct {
	BlockSize   int
	MaxBlockLen int
	MaxOrder    int
	SegmentSize int
	MaxSegments int
}

func normalizeLimits(cfg PackConfig) packLimits {
	limits := packLimits{
		BlockSize:   cfg.BlockSize,
		MaxBlockLen: cfg.MaxBlockLen,
		MaxOrder:    cfg.MaxOrder,
		SegmentSize: cfg.SegmentSize,
		MaxSegments: cfg.MaxSegments,
	}
	if limits.BlockSize <= 0 {
		limits.BlockSize = 256
	}
	if limits.MaxBlockLen <= 0 {
		limits.MaxBlockLen = 512
	}
	if limits.MaxOrder <= 0 {
		limits.MaxOrder = 8
	}
	if limits.SegmentSize <= 0 {
		limits.SegmentSize = 32
	}
	if limits.MaxSegments <= 0 {
		limits.MaxSegments = 32
	}
	return limits
}

func cloneInt32s(samples []int32) []int32 {
	if samples == nil {
		return nil
	}
	cloned := make([]int32, len(samples))
	copy(cloned, samples)
	return cloned
}

func checksumSamples(samples []int32) uint32 {
	hasher := crc32.NewIEEE()
	var encoded [4]byte
	for _, sample := range samples {
		binary.LittleEndian.PutUint32(encoded[:], uint32(sample))
		_, _ = hasher.Write(encoded[:])
	}
	return hasher.Sum32()
}

func encodeSamples(index int, samples []int32, limits packLimits) EncodedBlock {
	length := len(samples)
	raw := EncodedBlock{
		Index:    index,
		Length:   length,
		Start:    samples[0],
		Raw:      true,
		Samples:  cloneInt32s(samples),
		Bytes:    4 * length,
		Checksum: checksumSamples(samples),
	}
	best := raw

	maxOrder := limits.MaxOrder
	if maxOrder > length-1 {
		maxOrder = length - 1
	}
	if maxOrder > lpcMaxTemplateOrder {
		maxOrder = lpcMaxTemplateOrder
	}
	if maxOrder < 1 {
		return best
	}

	for order := 1; order <= maxOrder; order++ {
		for _, coefficients := range integerCoefficientSets(order) {
			candidate, ok := buildPackedCandidate(index, samples, order, 0, coefficients, limits)
			if ok && candidate.Bytes < best.Bytes {
				best = candidate
			}
		}

		if order <= lpcMaxLPCOrder {
			baseCoefficients := lpcCoefficients(samples, order)
			if baseCoefficients != nil {
				for _, scale := range []struct {
					shift int
					clamp float64
				}{
					{12, 64},
					{16, 16},
					{20, 4},
					{24, 2},
				} {
					coefficients := quantizeLPCCoefficients(baseCoefficients, scale.shift, scale.clamp)
					if coefficients == nil {
						continue
					}
					candidate, ok := buildPackedCandidate(index, samples, order, scale.shift, coefficients, limits)
					if ok && candidate.Bytes < best.Bytes {
						best = candidate
					}
				}
			}
		}
	}

	return best
}

func integerCoefficientSets(order int) [][]int32 {
	sets := make([][]int32, 0, 2)
	binomial := make([]int32, order)
	valid := true
	for lag := 1; lag <= order; lag++ {
		coefficient := binomialCoefficient(order, lag)
		if lag%2 == 0 {
			coefficient = -coefficient
		}
		if coefficient > int32Max || coefficient < int32Min {
			valid = false
			break
		}
		binomial[lag-1] = int32(coefficient)
	}
	if valid {
		sets = append(sets, binomial)
	}

	if order == 1 {
		for coefficient := -8; coefficient <= 8; coefficient++ {
			sets = append(sets, []int32{int32(coefficient)})
		}
	}
	if order == 2 {
		for first := -4; first <= 4; first++ {
			for second := -4; second <= 4; second++ {
				sets = append(sets, []int32{int32(first), int32(second)})
			}
		}
	}
	return sets
}

func binomialCoefficient(n, k int) int64 {
	if k < 0 || k > n {
		return 0
	}
	if k > n-k {
		k = n - k
	}
	result := int64(1)
	for i := 1; i <= k; i++ {
		result = result * int64(n-k+i) / int64(i)
	}
	return result
}

func buildPackedCandidate(
	index int,
	samples []int32,
	order int,
	shift int,
	coefficients []int32,
	limits packLimits,
) (EncodedBlock, bool) {
	length := len(samples)
	if order <= 0 || len(coefficients) != order || shift < 0 || shift > 24 {
		return EncodedBlock{}, false
	}

	residuals := make([]int32, length)
	for i := 1; i < order && i < length; i++ {
		residuals[i] = samples[i]
	}
	for i := order; i < length; i++ {
		prediction := int64(0)
		for lag := 1; lag <= order; lag++ {
			prediction += int64(coefficients[lag-1]) * int64(samples[i-lag])
		}
		prediction = roundPowerOfTwo(prediction, shift)
		residual := int64(samples[i]) - prediction
		if residual < int32Min || residual > int32Max {
			return EncodedBlock{}, false
		}
		residuals[i] = int32(residual)
	}

	segmentSize := limits.SegmentSize
	if segmentSize <= 0 {
		segmentSize = 32
	}
	segmentCount := (length + segmentSize - 1) / segmentSize
	segmentK := make([]int, segmentCount)
	var riceBitsTotal int64

	for segment := 0; segment < segmentCount; segment++ {
		begin := segment * segmentSize
		end := begin + segmentSize
		if end > length {
			end = length
		}
		predictedBegin := begin
		if predictedBegin < order {
			predictedBegin = order
		}
		if predictedBegin >= end {
			segmentK[segment] = 0
			continue
		}

		bestK := 0
		bestBits := int64(math.MaxInt64)
		for k := 0; k <= lpcMaxRiceK; k++ {
			bits := int64(0)
			for _, residual := range residuals[predictedBegin:end] {
				bits += riceBitLength(zigzagEncode(residual), k)
			}
			if bits < bestBits {
				bestBits = bits
				bestK = k
			}
		}
		segmentK[segment] = bestK
		riceBitsTotal += bestBits
	}

	// Start stores sample zero; Residuals[1:order] store the remaining seed
	// samples. Coeffs are fixed-width int32. Each SegmentK value is a 5-bit
	// Rice parameter, and segment Rice codes are packed into one byte stream.
	seedBytes := 4 * order
	coefficientBytes := 4 * order
	segmentTableBytes := (5*segmentCount + 7) / 8
	payloadBytes := int((riceBitsTotal + 7) / 8)
	blockBytes := lpcPackedOverhead + seedBytes + coefficientBytes + segmentTableBytes + payloadBytes
	return EncodedBlock{
		Index:      index,
		Order:      order,
		Length:     length,
		Start:      samples[0],
		Raw:        false,
		SegmentK:   segmentK,
		Residuals:  residuals,
		Coeffs:     cloneInt32s(coefficients),
		coeffShift: shift,
		Bytes:      blockBytes,
		Checksum:   checksumSamples(samples),
	}, true
}

func riceBitLength(value uint32, k int) int64 {
	quotient := value >> uint(k)
	return int64(k) + int64(quotient) + 1
}

func zigzagEncode(value int32) uint32 {
	if value >= 0 {
		return uint32(value) << 1
	}
	return uint32(-(value+1))*2 + 1
}

func roundPowerOfTwo(value int64, shift int) int64 {
	if shift <= 0 {
		return value
	}
	half := int64(1) << uint(shift-1)
	if value >= 0 {
		return (value + half) >> uint(shift)
	}
	magnitude := -value
	return -((magnitude + half) >> uint(shift))
}

func lpcCoefficients(samples []int32, order int) []float64 {
	length := len(samples)
	if order <= 0 || order >= length {
		return nil
	}

	augmented := make([][]float64, order)
	scale := 0.0
	for row := range augmented {
		augmented[row] = make([]float64, order+1)
	}

	for i := order; i < length; i++ {
		predicted := float64(samples[i])
		for first := 0; first < order; first++ {
			left := float64(samples[i-first-1])
			augmented[first][order] += left * predicted
			if magnitude := math.Abs(left * predicted); magnitude > scale {
				scale = magnitude
			}
			for second := 0; second < order; second++ {
				right := float64(samples[i-second-1])
				product := left * right
				augmented[first][second] += product
				if magnitude := math.Abs(product); magnitude > scale {
					scale = magnitude
				}
			}
		}
	}
	if scale == 0 {
		return nil
	}

	for column := 0; column < order; column++ {
		pivot := column
		for row := column + 1; row < order; row++ {
			if math.Abs(augmented[row][column]) > math.Abs(augmented[pivot][column]) {
				pivot = row
			}
		}
		if math.Abs(augmented[pivot][column]) <= 1e-14*scale {
			return nil
		}
		augmented[column], augmented[pivot] = augmented[pivot], augmented[column]

		for row := 0; row < order; row++ {
			if row == column {
				continue
			}
			factor := augmented[row][column] / augmented[column][column]
			if factor == 0 {
				continue
			}
			for columnIndex := column; columnIndex <= order; columnIndex++ {
				augmented[row][columnIndex] -= factor * augmented[column][columnIndex]
			}
		}
	}

	coefficients := make([]float64, order)
	for column := 0; column < order; column++ {
		coefficients[column] = augmented[column][order] / augmented[column][column]
		if math.IsNaN(coefficients[column]) || math.IsInf(coefficients[column], 0) {
			return nil
		}
	}
	return coefficients
}

func quantizeLPCCoefficients(coefficients []float64, shift int, clamp float64) []int32 {
	scale := float64(int64(1) << uint(shift))
	quantized := make([]int32, len(coefficients))
	for i, coefficient := range coefficients {
		if math.IsNaN(coefficient) || math.IsInf(coefficient, 0) {
			return nil
		}
		if coefficient > clamp {
			coefficient = clamp
		} else if coefficient < -clamp {
			coefficient = -clamp
		}
		value := math.Round(coefficient * scale)
		if value < int32Min || value > int32Max {
			return nil
		}
		quantized[i] = int32(value)
	}
	return quantized
}

func reconstructPacked(block EncodedBlock) ([]int32, error) {
	if len(block.Residuals) != block.Length || len(block.Coeffs) != block.Order {
		return nil, ErrInvalidRequest
	}
	if block.Order < 1 || block.Order > block.Length || block.coeffShift < 0 || block.coeffShift > 24 {
		return nil, ErrInvalidRequest
	}

	decoded := make([]int32, block.Length)
	first := int64(block.Start) + int64(block.Residuals[0])
	decoded[0] = int32(first)

	for i := 1; i < block.Order && i < block.Length; i++ {
		decoded[i] = block.Residuals[i]
	}
	for i := block.Order; i < block.Length; i++ {
		prediction := int64(0)
		for lag := 1; lag <= block.Order; lag++ {
			prediction += int64(block.Coeffs[lag-1]) * int64(decoded[i-lag])
		}
		prediction = roundPowerOfTwo(prediction, block.coeffShift)
		decoded[i] = int32(prediction + int64(block.Residuals[i]))
	}
	return decoded, nil
}
