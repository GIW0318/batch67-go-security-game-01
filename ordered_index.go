package task

import "encoding/binary"

// sortedStringSet is a deterministic randomized treap. It gives ordered
// traversal, O(log n) insertion/deletion and O(1) logical size without
// sorting a bucket on every read.
type sortedStringSet struct {
	root             *stringTreeNode
	size             int
	recordCache      []FindingRecord
	recordCacheValid bool
}

type stringTreeNode struct {
	id       string
	priority uint64
	left     *stringTreeNode
	right    *stringTreeNode
}

func newSortedStringSet() *sortedStringSet {
	return &sortedStringSet{}
}

func splitMix64(value uint64) uint64 {
	value += 0x9e3779b97f4a7c15
	value = (value ^ (value >> 30)) * 0xbf58476d1ce4e5b9
	value = (value ^ (value >> 27)) * 0x94d049bb133111eb
	return value ^ (value >> 31)
}

func stringPriority(id string) uint64 {
	hash := uint64(0xcbf29ce484222325)
	for index := 0; index < len(id); index++ {
		hash ^= uint64(id[index])
		hash *= 0x100000001b3
	}
	return splitMix64(hash)
}

func newStringTreeNode(id string) *stringTreeNode {
	return &stringTreeNode{id: id, priority: stringPriority(id)}
}

func rotateStringRight(node *stringTreeNode) *stringTreeNode {
	child := node.left
	node.left = child.right
	child.right = node
	return child
}

func rotateStringLeft(node *stringTreeNode) *stringTreeNode {
	child := node.right
	node.right = child.left
	child.left = node
	return child
}

func insertStringNode(node *stringTreeNode, added *stringTreeNode) (*stringTreeNode, bool) {
	if node == nil {
		return added, true
	}
	if added.id == node.id {
		return node, false
	}
	if added.id < node.id {
		child, inserted := insertStringNode(node.left, added)
		node.left = child
		if node.left.priority > node.priority {
			node = rotateStringRight(node)
		}
		return node, inserted
	}
	child, inserted := insertStringNode(node.right, added)
	node.right = child
	if node.right.priority > node.priority {
		node = rotateStringLeft(node)
	}
	return node, inserted
}

func (set *sortedStringSet) insert(id string) bool {
	if set == nil {
		return false
	}
	root, inserted := insertStringNode(set.root, newStringTreeNode(id))
	set.root = root
	if inserted {
		set.size++
		set.recordCacheValid = false
	}
	return inserted
}

func deleteStringNode(node *stringTreeNode, id string) (*stringTreeNode, bool) {
	if node == nil {
		return nil, false
	}
	if id < node.id {
		child, removed := deleteStringNode(node.left, id)
		node.left = child
		return node, removed
	}
	if id > node.id {
		child, removed := deleteStringNode(node.right, id)
		node.right = child
		return node, removed
	}
	if node.left == nil {
		return node.right, true
	}
	if node.right == nil {
		return node.left, true
	}
	if node.left.priority > node.right.priority {
		node = rotateStringRight(node)
		node.right, _ = deleteStringNode(node.right, id)
	} else {
		node = rotateStringLeft(node)
		node.left, _ = deleteStringNode(node.left, id)
	}
	return node, true
}

func (set *sortedStringSet) delete(id string) bool {
	if set == nil {
		return false
	}
	root, removed := deleteStringNode(set.root, id)
	set.root = root
	if removed {
		set.size--
		set.recordCacheValid = false
	}
	return removed
}

func (set *sortedStringSet) invalidateRecordCache() {
	if set == nil {
		return
	}
	set.recordCacheValid = false
	set.recordCache = nil
}

func (set *sortedStringSet) first() (string, bool) {
	if set == nil || set.root == nil {
		return "", false
	}
	node := set.root
	for node.left != nil {
		node = node.left
	}
	return node.id, true
}

func (set *sortedStringSet) appendSorted(destination []string) []string {
	if set == nil || set.root == nil {
		return destination
	}
	stack := make([]*stringTreeNode, 0, 64)
	node := set.root
	for node != nil || len(stack) > 0 {
		for node != nil {
			stack = append(stack, node)
			node = node.left
		}
		node = stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		destination = append(destination, node.id)
		node = node.right
	}
	return destination
}

func dueSortKey(dueAt uint64, findingID string) string {
	var prefix [8]byte
	binary.BigEndian.PutUint64(prefix[:], dueAt)
	return string(prefix[:]) + findingID
}

func dueAtFromSortKey(key string) uint64 {
	return binary.BigEndian.Uint64([]byte(key[:8]))
}
