package sample

import "testing"

func TestPasses(t *testing.T) {
	t.Run("T5: adds", func(t *testing.T) {})
}

func TestNeedsPodman(t *testing.T) {
	t.Skip("podman is not installed")
}
