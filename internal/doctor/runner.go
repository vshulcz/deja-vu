package doctor

import "sync"

// Check is one probe a doctor run performs: it yields its row for the report.
// The CLI keeps the wiring and the check bodies; the runner here only fixes
// how the probes run — concurrently, within a small band — and the order the
// rows land in: the order the checks were given, whatever order they finish
// in, so the JSON and the text report keep reading the same way they always
// have.
type Check[R any] interface {
	Run() R
}

// RunOrdered runs every check concurrently, at most band at a time, and
// returns the rows in the checks' order, whatever order they finish in. A
// band of zero or less runs one check at a time.
func RunOrdered[R any](band int, checks []Check[R]) []R {
	rows := make([]R, len(checks))
	if len(checks) == 0 {
		return rows
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, max(band, 1))
	for i, check := range checks {
		wg.Add(1)
		go func(i int, check Check[R]) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			rows[i] = check.Run()
		}(i, check)
	}
	wg.Wait()
	return rows
}
