package webdav

import "testing"

func TestSyncBackoffFactor(t *testing.T) {
	for n, quiere := range map[int]int{-1: 1, 0: 1, 1: 2, 3: 8, 4: 15, 5: 15, 62: 15, 63: 15, 64: 15, 1000: 15} {
		if got := SyncBackoffFactor(n); got != quiere {
			t.Errorf("SyncBackoffFactor(%d) = %d; se esperaba %d", n, got, quiere)
		}
	}
}
