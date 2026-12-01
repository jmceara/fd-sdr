package version

import (
	"regexp"
	"testing"
)

func TestStringHasFourNumbers(t *testing.T) {
	if got := String(); !regexp.MustCompile(`^\d+\.\d+\.\d+\.\d+$`).MatchString(got) {
		t.Fatalf("version %q is not MAJOR.MINOR.PATCH.BUILD (merge conflict left in version/?)", got)
	}
}
