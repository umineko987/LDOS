package gallery

// Cancel stops the active download and waits for cleanup. An unknown ID is false.
func (r *Runner) Cancel(id string) bool {
	r.mu.Lock()
	active := r.active[id]
	r.mu.Unlock()
	if active == nil {
		return false
	}
	active.cancel()
	<-active.done
	return true
}

// StopAll cancels the current snapshot concurrently and waits for cleanup. The
// scheduler must stop submitting new work first; the Runner remains reusable.
func (r *Runner) StopAll() {
	r.mu.Lock()
	active := make([]*activeRun, 0, len(r.active))
	for _, process := range r.active {
		active = append(active, process)
		process.cancel()
	}
	r.mu.Unlock()
	for _, process := range active {
		<-process.done
	}
}

func (r *Runner) ActiveCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.active)
}
