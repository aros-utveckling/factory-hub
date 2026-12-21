package parallelpanic

import (
	"testing"
	"time"
)

var started = make(chan struct{})

func TestSlow(t *testing.T) {
	t.Parallel()
	t.Run("T5: waits", func(t *testing.T) {
		close(started)
		time.Sleep(2 * time.Minute)
	})
}

func TestPanics(t *testing.T) {
	t.Parallel()
	<-started
	panic("boom")
}
