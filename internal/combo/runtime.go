package combo

import "sync"

var (
	runtimeMu sync.RWMutex
	current   *Service
)

func Register(svc *Service) {
	runtimeMu.Lock()
	current = svc
	runtimeMu.Unlock()
}

func Current() *Service {
	runtimeMu.RLock()
	defer runtimeMu.RUnlock()
	return current
}
