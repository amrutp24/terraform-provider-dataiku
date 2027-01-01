package dataiku

import "sync"

// keyedLocks hands out one mutex for each key, made the first time the key
// is asked for. The zero value is ready to use.
type keyedLocks struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// lock takes the mutex for key and returns the call that releases it.
func (k *keyedLocks) lock(key string) func() {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = map[string]*sync.Mutex{}
	}
	mutex, known := k.locks[key]
	if !known {
		mutex = &sync.Mutex{}
		k.locks[key] = mutex
	}
	k.mu.Unlock()

	mutex.Lock()
	return mutex.Unlock
}
