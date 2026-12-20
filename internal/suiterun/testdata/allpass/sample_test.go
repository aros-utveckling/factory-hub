package sample

import "testing"

func TestNumbered(t *testing.T) {
	t.Run("T5: adds", func(t *testing.T) {})
	t.Run("T6: subtracts", func(t *testing.T) {})
}

func TestUntagged(t *testing.T) {}

func TestNeedsPodman(t *testing.T) {
	t.Skip("podman is not installed")
}
