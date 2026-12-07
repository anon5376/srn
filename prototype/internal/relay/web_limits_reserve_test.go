package relay

import "testing"

// A relay whose byte limits are below the per-open handshake reserve would
// confirm web parking yet refuse every visitor, so configuration rejects it.
func TestWebLimitsRejectBudgetsBelowHandshakeReserve(t *testing.T) {
	small := int64(WebHandshakeReserve - 1)
	for name, mutate := range map[string]func(*WebLimits){
		"circuit bytes": func(l *WebLimits) { l.Bytes = small },
		"site hourly":   func(l *WebLimits) { l.SiteHourly = small },
		"global hourly": func(l *WebLimits) { l.GlobalHourly = small },
	} {
		l := DefaultWebLimits()
		mutate(&l)
		if l.Validate() == nil {
			t.Errorf("%s below the handshake reserve was accepted", name)
		}
		l.Total = 0 // free tier disabled: budgets are irrelevant
		if err := l.Validate(); err != nil {
			t.Errorf("%s with the free tier disabled: %v", name, err)
		}
	}
	if err := DefaultWebLimits().Validate(); err != nil {
		t.Fatal(err)
	}
}
