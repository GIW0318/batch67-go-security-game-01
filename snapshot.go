package task

import (
	"encoding/base64"
	"encoding/json"
	"hash/crc32"
	"sort"
)

const (
	snapshotMagic   = "gsb-vehicle-suspension-ledger"
	snapshotVersion = 1
)

type snapshotEnvelope struct {
	Magic    string `json:"magic"`
	Version  int    `json:"version"`
	Checksum uint32 `json:"checksum"`
	Payload  string `json:"payload"`
}

type snapshotData struct {
	Config     SuspensionConfig  `json:"config"`
	Generation uint64            `json:"generation"`
	Revision   uint64            `json:"revision"`
	Sequence   uint64            `json:"sequence"`
	Stats      SuspensionStats   `json:"stats"`
	Dirty      []string          `json:"dirty"`
	Vehicles   []snapshotVehicle `json:"vehicles"`
}

type snapshotVehicle struct {
	ID           string          `json:"id"`
	Record       VehicleRecord   `json:"record"`
	Version      uint64          `json:"version"`
	Axles        []snapshotAxle  `json:"axles"`
	Cargo        []snapshotCargo `json:"cargo"`
	Order        []string        `json:"order"`
	PendingAxles []int           `json:"pending_axles,omitempty"`
}

type snapshotAxle struct {
	Offset      int  `json:"offset"`
	SpringRate  int  `json:"spring_rate"`
	Attached    bool `json:"attached"`
	Load        int  `json:"load"`
	Compression int  `json:"compression"`
}

type snapshotCargo struct {
	Cargo CargoRecord `json:"cargo"`
	Seq   uint64      `json:"seq"`
}

// Snapshot exports the complete ledger as opaque, checksummed bytes.
func (v *VehicleSuspensionLedger) Snapshot() ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	vehicleIDs := make([]string, 0, len(v.vehicles))
	for vehicleID := range v.vehicles {
		vehicleIDs = append(vehicleIDs, vehicleID)
	}
	sort.Strings(vehicleIDs)

	data := snapshotData{
		Config:     v.cfg,
		Generation: v.generation,
		Revision:   v.revision,
		Sequence:   v.sequence,
		Stats:      v.stats,
		Dirty:      append([]string(nil), v.dirty...),
		Vehicles:   make([]snapshotVehicle, 0, len(vehicleIDs)),
	}

	for _, vehicleID := range vehicleIDs {
		vehicle := v.vehicles[vehicleID]
		snapshotVehicleData := snapshotVehicle{
			ID:      vehicleID,
			Record:  vehicle.record,
			Version: vehicle.version,
			Axles:   make([]snapshotAxle, len(vehicle.axles)),
			Cargo:   make([]snapshotCargo, 0, len(vehicle.cargo)),
			Order:   append([]string(nil), vehicle.order...),
		}
		for index, axle := range vehicle.axles {
			snapshotVehicleData.Axles[index] = snapshotAxle{
				Offset:      axle.spec.Offset,
				SpringRate:  axle.spec.SpringRate,
				Attached:    axle.attached,
				Load:        axle.load,
				Compression: axle.compression,
			}
		}

		cargoIDs := make([]string, 0, len(vehicle.cargo))
		for cargoID := range vehicle.cargo {
			cargoIDs = append(cargoIDs, cargoID)
		}
		sort.Strings(cargoIDs)
		for _, cargoID := range cargoIDs {
			cargo := vehicle.cargo[cargoID]
			snapshotVehicleData.Cargo = append(snapshotVehicleData.Cargo, snapshotCargo{
				Cargo: cargo.cargo,
				Seq:   cargo.seq,
			})
		}

		if len(vehicle.pendingAxles) > 0 {
			pending := make([]int, 0, len(vehicle.pendingAxles))
			for axleIndex := range vehicle.pendingAxles {
				pending = append(pending, axleIndex)
			}
			sort.Ints(pending)
			snapshotVehicleData.PendingAxles = pending
		}
		data.Vehicles = append(data.Vehicles, snapshotVehicleData)
	}

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: crc32.ChecksumIEEE(payload),
		Payload:  base64.StdEncoding.EncodeToString(payload),
	}
	return json.Marshal(envelope)
}

// Restore replaces the whole ledger with a validated snapshot. Malformed or
// inconsistent payloads leave the live ledger untouched.
func (v *VehicleSuspensionLedger) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	payload, err := base64.StdEncoding.DecodeString(envelope.Payload)
	if err != nil || crc32.ChecksumIEEE(payload) != envelope.Checksum {
		return ErrBadSnapshot
	}

	var snapshot snapshotData
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if !validConfig(snapshot.Config) {
		return ErrBadSnapshot
	}

	restored := NewVehicleSuspensionLedger(snapshot.Config)
	restored.generation = snapshot.Generation
	restored.revision = snapshot.Revision
	restored.sequence = snapshot.Sequence
	restored.stats = snapshot.Stats
	restored.stats.Generation = snapshot.Generation
	restored.stats.Revision = snapshot.Revision
	restored.dirty = append([]string(nil), snapshot.Dirty...)
	restored.dirtySet = make(map[string]struct{}, len(snapshot.Dirty))
	for _, vehicleID := range snapshot.Dirty {
		restored.dirtySet[vehicleID] = struct{}{}
	}

	for _, vehicleData := range snapshot.Vehicles {
		vehicle := &suspensionVehicle{
			record:       vehicleData.Record,
			axles:        make([]suspensionAxle, len(vehicleData.Axles)),
			cargo:        make(map[string]*suspensionCargo, len(vehicleData.Cargo)),
			order:        append([]string(nil), vehicleData.Order...),
			version:      vehicleData.Version,
			pendingAxles: make(map[int]struct{}, len(vehicleData.PendingAxles)),
		}
		for index, axleData := range vehicleData.Axles {
			vehicle.axles[index] = suspensionAxle{
				spec: AxleSpec{
					Offset:     axleData.Offset,
					SpringRate: axleData.SpringRate,
				},
				attached:    axleData.Attached,
				load:        axleData.Load,
				compression: axleData.Compression,
			}
		}
		for _, cargoData := range vehicleData.Cargo {
			cargo := cargoData.Cargo
			vehicle.cargo[cargo.CargoID] = &suspensionCargo{cargo: cargo, seq: cargoData.Seq}
		}
		for _, axleIndex := range vehicleData.PendingAxles {
			vehicle.pendingAxles[axleIndex] = struct{}{}
		}
		restored.vehicles[vehicleData.ID] = vehicle
	}

	if err := restored.Validate(); err != nil {
		return ErrBadSnapshot
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.cfg = restored.cfg
	v.generation = restored.generation
	v.revision = restored.revision
	v.sequence = restored.sequence
	v.vehicles = restored.vehicles
	v.dirty = restored.dirty
	v.dirtySet = restored.dirtySet
	v.stats = restored.stats
	return nil
}
