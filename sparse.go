package cq

import "github.com/RoaringBitmap/roaring/v2"

type SparseBitset struct {
	ids *roaring.Bitmap
}

func NewSparseBitset(ids ...uint32) *SparseBitset {
	result := roaring.New()
	if len(ids) > 0 {
		result.AddMany(ids)
	}
	return &SparseBitset{ids: result}
}

func (b *SparseBitset) Add(id uint32) {
	b.ids.Add(id)
}

func (b *SparseBitset) Contains(id uint32) bool {
	return b.ids.Contains(id)
}

func (b *SparseBitset) Len() uint64 {
	return b.ids.GetCardinality()
}

func (b *SparseBitset) Intersect(other *SparseBitset) *SparseBitset {
	return &SparseBitset{ids: roaring.And(b.ids, other.ids)}
}
