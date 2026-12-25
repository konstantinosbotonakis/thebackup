package system

import (
	"errors"
	"strings"
	"testing"
)

func TestTogether(t *testing.T) {
	first, second := errors.New("first"), errors.New("second")
	started := make(chan bool)
	err := Together(
		func() error { <-started; return first },
		func() error { started <- true; return second },
	)
	if err != first {
		t.Fatal("the order of the errors depends on the speed", err)
	}
	if Together(func() error { return nil }, func() error { return nil }) != nil {
		t.Fatal("unexpected error")
	}
	defer func() {
		if crash, _ := recover().(string); !strings.HasPrefix(crash, "lost") {
			t.Fatal("a crash must reach the caller", crash)
		}
	}()
	Together(func() error { panic("lost") })
}
