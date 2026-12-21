package blocking

import (
	"fmt"
	"os"
	"testing"
	"time"
)

func TestBlocks(t *testing.T) {
	t.Run("T5: waits until stopped", func(t *testing.T) {
		ppid := os.Getppid()
		fmt.Printf("GOTEST_PID=%d\n", ppid)
		deadline := time.Now().Add(2 * time.Minute)
		for os.Getppid() == ppid && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
	})
}
