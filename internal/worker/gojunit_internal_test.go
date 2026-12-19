package worker

import (
	"os"
	"strings"
	"testing"
)

// testdata/go-junit.xml is real gotestsum v1.13.0 output (--junitfile)
// of a Go test with t.Run("T3: grows") and t.Run("T4 grows"). Go names the
// cases TestSnake/T3:_grows and TestSnake/T4_grows: T3 is a whole word,
// T4 is not, as the results rule tells Claude (WK-52).
func TestWK52_GoSubtestNames(t *testing.T) {
	data, err := os.ReadFile("testdata/go-junit.xml")
	if err != nil {
		t.Fatal(err)
	}
	got := testResults([]int64{3, 4}, []resultFile{{Name: "go.xml", Data: data}}, testRunEnd{})
	if got[0].Result != resultPass {
		t.Errorf("T3: %+v", got[0])
	}
	if got[1].Result != resultBlocked || !strings.Contains(got[1].Log, "Missing: no result for T4") {
		t.Errorf("T4: %+v", got[1])
	}
	if !strings.Contains(resultsRule, `t.Run("T3: grows") works and t.Run("T3 grows") does not`) {
		t.Error("the results rule does not explain Go subtest names")
	}
}
