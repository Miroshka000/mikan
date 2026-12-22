package bottext

import (
	"strings"
	"testing"
)

// The trial's texts are plain: every one is there in both languages, and none has a dash.
func TestTrialTexts(t *testing.T) {
	for name, w := range map[string]*WordTable{"ru": &ru, "en": &en} {
		for field, s := range map[string]string{"trial": w.Trial, "trialDone": w.TrialDone, "trialUsed": w.TrialUsed, "trialOff": w.TrialOff, "trialOpen": w.TrialOpen, "trialFail": w.TrialFail,
			"trialPaid": w.TrialPaid, "trialTitle": w.TrialTitle, "trialNotGiven": w.TrialNotGiven} {
			if s == "" || strings.ContainsAny(s, "—–") {
				t.Errorf("%s.%s is empty or has a dash: %q", name, field, s)
			}
		}
	}
}
