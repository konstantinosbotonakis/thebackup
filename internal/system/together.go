package system

import (
	"fmt"
	"runtime/debug"
	"sync"
)

// Together runs steps that do not need each other at the same time and returns
// the first error in the order of the steps. A crash in a step reaches the
// caller, as if the steps had run one after the other.
func Together(steps ...func() error) error {
	errs := make([]error, len(steps))
	crashes := make([]any, len(steps))
	var wg sync.WaitGroup
	for i, step := range steps {
		wg.Go(func() {
			defer func() {
				if crash := recover(); crash != nil {
					crashes[i] = fmt.Sprintf("%v\n%s", crash, debug.Stack())
				}
			}()
			errs[i] = step()
		})
	}
	wg.Wait()
	for i := range steps {
		if crashes[i] != nil {
			panic(crashes[i])
		}
		if errs[i] != nil {
			return errs[i]
		}
	}
	return nil
}
