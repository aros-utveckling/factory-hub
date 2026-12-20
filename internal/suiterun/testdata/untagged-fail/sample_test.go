package sample

import "testing"

func TestNumbered(t *testing.T) {
	t.Run("T5: adds", func(t *testing.T) {})
	t.Run("T6: subtracts", func(t *testing.T) {})
}

func TestUntaggedBreaks(t *testing.T) {
	t.Fatal("broken on purpose")
}
