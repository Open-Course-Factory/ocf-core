package services

import "sync"

// LabPortObserver is told each cable change of a lab run that no server
// keeps: runSessionID is the run's terminal, whose page runs its switch.
type LabPortObserver func(runSessionID, machine, port string, connected bool)

var labPortChanged labPortObserver

// SetLabPortObserver registers the handler of cable changes, replacing any
// previous one; nil unregisters. The scenarios module subscribes, so this
// module never imports it (as SetConsoleAttachedObserver).
func SetLabPortObserver(observer LabPortObserver) {
	labPortChanged.mu.Lock()
	defer labPortChanged.mu.Unlock()
	labPortChanged.observer = observer
}

type labPortObserver struct {
	mu       sync.RWMutex
	observer LabPortObserver
}

func (o *labPortObserver) notify(runSessionID, machine, port string, connected bool) {
	o.mu.RLock()
	observer := o.observer
	o.mu.RUnlock()
	if observer != nil {
		observer(runSessionID, machine, port, connected)
	}
}
