package task

import "sort"

// The rank index is a B+ tree keyed by score descending and sequence
// ascending. Leaves hold the score records, internal nodes hold only the
// minimum key of each child and subtree counts. A high fan-out keeps lookup
// paths short while subtree counts provide exact order statistics without
// scanning or sorting the active table.
const (
	rankLeafMax     = 64
	rankInternalMax = 64
)

type rankKey struct {
	score    int64
	sequence uint64
}

func rankKeyLess(a, b rankKey) bool {
	if a.score != b.score {
		return a.score > b.score
	}
	return a.sequence < b.sequence
}

func rankKeyEqual(a, b rankKey) bool {
	return a.score == b.score && a.sequence == b.sequence
}

func scoreKey(st *scoreState) rankKey {
	return rankKey{score: st.score, sequence: st.sequence}
}

type rankNode struct {
	leaf     bool
	keys     []rankKey
	entries  []*scoreState
	children []*rankNode
	count    int
}

type rankTree struct {
	root *rankNode
}

func (n *rankNode) minKey() rankKey {
	if n == nil || len(n.keys) == 0 {
		return rankKey{}
	}
	return n.keys[0]
}

func (n *rankNode) rebuildInternal() {
	if n == nil || n.leaf {
		return
	}
	n.keys = n.keys[:0]
	n.count = 0
	for _, child := range n.children {
		n.keys = append(n.keys, child.minKey())
		n.count += child.count
	}
}

func (t *rankTree) insert(st *scoreState) {
	key := scoreKey(st)
	if t.root == nil {
		t.root = &rankNode{
			leaf:    true,
			keys:    []rankKey{key},
			entries: []*scoreState{st},
			count:   1,
		}
		return
	}
	if right := insertRankNode(t.root, key, st); right != nil {
		left := t.root
		t.root = &rankNode{
			children: []*rankNode{left, right},
			count:    left.count + right.count,
		}
		t.root.rebuildInternal()
	}
}

func insertRankNode(n *rankNode, key rankKey, st *scoreState) *rankNode {
	if n.leaf {
		idx := sort.Search(len(n.keys), func(i int) bool {
			return !rankKeyLess(n.keys[i], key)
		})
		n.keys = append(n.keys, rankKey{})
		copy(n.keys[idx+1:], n.keys[idx:])
		n.keys[idx] = key
		n.entries = append(n.entries, nil)
		copy(n.entries[idx+1:], n.entries[idx:])
		n.entries[idx] = st
		n.count++
		if len(n.entries) <= rankLeafMax {
			return nil
		}
		mid := len(n.entries) / 2
		right := &rankNode{
			leaf:    true,
			keys:    append([]rankKey(nil), n.keys[mid:]...),
			entries: append([]*scoreState(nil), n.entries[mid:]...),
			count:   len(n.entries) - mid,
		}
		n.keys = n.keys[:mid]
		n.entries = n.entries[:mid]
		n.count = mid
		return right
	}

	idx := rankChildIndex(n, key)
	right := insertRankNode(n.children[idx], key, st)
	n.count++
	n.keys[idx] = n.children[idx].minKey()
	if right == nil {
		return nil
	}
	n.children = append(n.children, nil)
	copy(n.children[idx+2:], n.children[idx+1:])
	n.children[idx+1] = right
	n.keys = append(n.keys, rankKey{})
	copy(n.keys[idx+2:], n.keys[idx+1:])
	n.keys[idx+1] = right.minKey()
	if len(n.children) <= rankInternalMax {
		return nil
	}
	mid := len(n.children) / 2
	rightNode := &rankNode{
		children: append([]*rankNode(nil), n.children[mid:]...),
	}
	n.children = n.children[:mid]
	n.rebuildInternal()
	rightNode.rebuildInternal()
	return rightNode
}

func rankChildIndex(n *rankNode, key rankKey) int {
	if len(n.children) == 0 {
		return 0
	}
	idx := sort.Search(len(n.keys), func(i int) bool {
		return rankKeyLess(key, n.keys[i])
	}) - 1
	if idx < 0 {
		return 0
	}
	return idx
}

func (t *rankTree) remove(st *scoreState) {
	if t.root == nil {
		return
	}
	empty := removeRankNode(t.root, scoreKey(st))
	if !empty {
		for !t.root.leaf && len(t.root.children) == 1 {
			t.root = t.root.children[0]
		}
		return
	}
	t.root = nil
}

func removeRankNode(n *rankNode, key rankKey) bool {
	if n.leaf {
		idx := sort.Search(len(n.keys), func(i int) bool {
			return !rankKeyLess(n.keys[i], key)
		})
		if idx >= len(n.keys) || !rankKeyEqual(n.keys[idx], key) {
			return false
		}
		copy(n.keys[idx:], n.keys[idx+1:])
		n.keys = n.keys[:len(n.keys)-1]
		copy(n.entries[idx:], n.entries[idx+1:])
		n.entries = n.entries[:len(n.entries)-1]
		n.count--
		return len(n.entries) == 0
	}

	idx := rankChildIndex(n, key)
	childEmpty := removeRankNode(n.children[idx], key)
	n.count--
	if !childEmpty {
		n.keys[idx] = n.children[idx].minKey()
		return false
	}
	copy(n.children[idx:], n.children[idx+1:])
	n.children = n.children[:len(n.children)-1]
	copy(n.keys[idx:], n.keys[idx+1:])
	n.keys = n.keys[:len(n.keys)-1]
	if len(n.children) == 0 {
		n.count = 0
		return true
	}
	n.rebuildInternal()
	return false
}

func (t *rankTree) rankOf(st *scoreState) (rank int, comparisons int, found bool) {
	key := scoreKey(st)
	before := 0
	for n := t.root; n != nil; {
		comparisons++
		if n.leaf {
			idx := sort.Search(len(n.keys), func(i int) bool {
				return !rankKeyLess(n.keys[i], key)
			})
			if idx >= len(n.keys) || !rankKeyEqual(n.keys[idx], key) {
				return 0, 0, false
			}
			return before + idx + 1, comparisons, true
		}
		idx := rankChildIndex(n, key)
		for i := 0; i < idx; i++ {
			before += n.children[i].count
		}
		n = n.children[idx]
	}
	return 0, 0, false
}

func (t *rankTree) top(limit int) []RankEntry {
	if limit <= 0 || t.root == nil {
		return nil
	}
	out := make([]RankEntry, 0, limit)
	appendTopRank(t.root, 0, limit, &out)
	return out
}

func appendTopRank(n *rankNode, offset, limit int, out *[]RankEntry) {
	if n == nil || len(*out) >= limit {
		return
	}
	if n.leaf {
		for i, st := range n.entries {
			if len(*out) >= limit {
				return
			}
			*out = append(*out, RankEntry{
				PlayerID: st.playerID,
				Score:    st.score,
				Rank:     offset + i + 1,
				Season:   st.season,
				Sequence: st.sequence,
			})
		}
		return
	}
	for _, child := range n.children {
		if len(*out) >= limit {
			return
		}
		appendTopRank(child, offset, limit, out)
		offset += child.count
	}
}

func (t *rankTree) scores() []RankEntry {
	if t.root == nil {
		return nil
	}
	out := make([]RankEntry, 0, t.root.count)
	collectRankEntries(t.root, 0, &out)
	return out
}

func collectRankEntries(n *rankNode, offset int, out *[]RankEntry) {
	if n.leaf {
		for i, st := range n.entries {
			*out = append(*out, RankEntry{
				PlayerID: st.playerID,
				Score:    st.score,
				Rank:     offset + i + 1,
				Season:   st.season,
				Sequence: st.sequence,
			})
		}
		return
	}
	for _, child := range n.children {
		collectRankEntries(child, offset, out)
		offset += child.count
	}
}

func (t *rankTree) topScore() int64 {
	n := t.root
	for n != nil && !n.leaf {
		if len(n.children) == 0 {
			return 0
		}
		n = n.children[0]
	}
	if n == nil || len(n.entries) == 0 {
		return 0
	}
	return n.entries[0].score
}
