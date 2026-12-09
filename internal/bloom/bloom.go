package bloom

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
	"math/bits"
	"sync"
)

const (
	minBits    = 64
	maxHashes  = 30
	minHashes  = 1
	defaultFPR = 0.01
)

type Filter struct {
	mu sync.RWMutex

	bits []uint64
	m    uint64
	k    uint64

	capacity uint64
	fpRate   float64

	added uint64
}

func New(capacity uint64, fpRate float64) *Filter {
	if capacity == 0 {
		capacity = 1
	}
	if !(fpRate > 0 && fpRate < 1) {
		fpRate = defaultFPR
	}

	ln2 := math.Ln2
	mF := -float64(capacity) * math.Log(fpRate) / (ln2 * ln2)
	m := uint64(math.Ceil(mF))
	if m < minBits {
		m = minBits
	}
	m = nextPow2(m)

	k := uint64(math.Round(float64(m) / float64(capacity) * ln2))
	if k < minHashes {
		k = minHashes
	}
	if k > maxHashes {
		k = maxHashes
	}

	return &Filter{
		bits:     make([]uint64, m/64),
		m:        m,
		k:        k,
		capacity: capacity,
		fpRate:   fpRate,
	}
}

func (f *Filter) Add(data []byte) {
	h1, h2 := hashPair(data)
	mask := f.m - 1

	f.mu.Lock()
	defer f.mu.Unlock()

	isNew := false
	for i := uint64(0); i < f.k; i++ {
		pos := (h1 + i*h2) & mask
		word, bit := pos>>6, uint64(1)<<(pos&63)
		if f.bits[word]&bit == 0 {
			isNew = true
			f.bits[word] |= bit
		}
	}
	if isNew {
		f.added++
	}
}

func (f *Filter) Test(data []byte) bool {
	h1, h2 := hashPair(data)
	mask := f.m - 1

	f.mu.RLock()
	defer f.mu.RUnlock()

	for i := uint64(0); i < f.k; i++ {
		pos := (h1 + i*h2) & mask
		if f.bits[pos>>6]&(uint64(1)<<(pos&63)) == 0 {
			return false
		}
	}
	return true
}

func (f *Filter) TestAndAdd(data []byte) (existed bool) {
	h1, h2 := hashPair(data)
	mask := f.m - 1

	f.mu.Lock()
	defer f.mu.Unlock()

	missing := false
	for i := uint64(0); i < f.k; i++ {
		pos := (h1 + i*h2) & mask
		word, bit := pos>>6, uint64(1)<<(pos&63)
		if f.bits[word]&bit == 0 {
			missing = true
			f.bits[word] |= bit
		}
	}
	if missing {
		f.added++
		return false
	}
	return true
}

func (f *Filter) Bits() uint64 { return f.m }

func (f *Filter) Hashes() uint64 { return f.k }

func (f *Filter) Capacity() uint64 { return f.capacity }

func (f *Filter) FPRate() float64 { return f.fpRate }

func (f *Filter) Added() uint64 {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.added
}

func (f *Filter) FillRatio() float64 {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return float64(f.setBits()) / float64(f.m)
}

func (f *Filter) EstimateCount() float64 {
	f.mu.RLock()
	defer f.mu.RUnlock()

	x := float64(f.setBits())
	m := float64(f.m)
	if x <= 0 {
		return 0
	}
	if x >= m {
		return math.Inf(1)
	}
	return -(m / float64(f.k)) * math.Log(1-x/m)
}

func (f *Filter) setBits() uint64 {
	var n uint64
	for _, w := range f.bits {
		n += uint64(bits.OnesCount64(w))
	}
	return n
}

func hashPair(data []byte) (h1, h2 uint64) {
	sum := sha256.Sum256(data)
	h1 = binary.LittleEndian.Uint64(sum[0:8])
	h2 = binary.LittleEndian.Uint64(sum[8:16])
	if h2 == 0 {
		h2 = 0x9e3779b97f4a7c15
	}
	h2 |= 1
	return h1, h2
}

func nextPow2(v uint64) uint64 {
	if v <= 1 {
		return 1
	}
	v--
	v |= v >> 1
	v |= v >> 2
	v |= v >> 4
	v |= v >> 8
	v |= v >> 16
	v |= v >> 32
	return v + 1
}
