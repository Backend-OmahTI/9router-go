package bootstrap

import (
	"testing"
)

func TestSelectComboMembersPerFamilyCheapest(t *testing.T) {
	cat := []inferModel{
		mkModel("ag/claude-opus-5-5", 1.2, 6),
		mkModel("cc/claude-opus-5-5", 0.5, 2.5), // cheapest claude -> wins family
		mkModel("az/claude-opus-5-5", 2.0, 10),
		mkModel("ag/gemini-4-neon", 0.066, 0.33),
		mkModel("az/gpt-6.2-astra", 0.008, 0.04), // cheapest overall
		mkModel("oai/gpt-6.2-astra", 0.5, 2),
		mkModel("ali/deepseek-v4.1-flash", 0.03, 0.12),
	}
	got := selectComboMembers(cat, "inferhub", true, 0)

	// One cheapest provider per family (claude, gemini, gpt, deepseek = 4),
	// ordered by blended price: gpt 0.048 < deepseek 0.15 < gemini 0.396 < claude 3.0.
	want := []string{
		"inferhub/az/gpt-6.2-astra",
		"inferhub/ali/deepseek-v4.1-flash",
		"inferhub/ag/gemini-4-neon",
		"inferhub/cc/claude-opus-5-5",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d members %v, want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("member[%d] = %q, want %q (full: %v)", i, got[i], want[i], got)
		}
	}
}

func TestSelectComboMembersNoPerFamily(t *testing.T) {
	cat := []inferModel{
		mkModel("ag/claude-opus-5-5", 1.2, 6),
		mkModel("cc/claude-opus-5-5", 0.5, 2.5),
		mkModel("az/gpt-6.2-astra", 0.008, 0.04),
	}
	got := selectComboMembers(cat, "inferhub", false, 2)
	if len(got) != 2 {
		t.Fatalf("max=2 not honoured, got %v", got)
	}
	if got[0] != "inferhub/az/gpt-6.2-astra" {
		t.Errorf("cheapest first = %q, want gpt", got[0])
	}
	if got[1] != "inferhub/cc/claude-opus-5-5" {
		t.Errorf("second = %q, want cheapest claude (cc)", got[1])
	}
}

func TestSelectComboMembersUnpricedLast(t *testing.T) {
	cat := []inferModel{
		mkModel("ag/mystery-model", 0, 0), // unpriced
		mkModel("az/gpt-6.2-astra", 0.008, 0.04),
	}
	got := selectComboMembers(cat, "inferhub", false, 0)
	if got[0] != "inferhub/az/gpt-6.2-astra" {
		t.Errorf("priced must lead: %v", got)
	}
	if got[len(got)-1] != "inferhub/ag/mystery-model" {
		t.Errorf("unpriced must be last: %v", got)
	}
}

func mkModel(id string, in, out float64) inferModel {
	var m inferModel
	m.ID = id
	m.Pricing.MinAskIn = in
	m.Pricing.MinAskOut = out
	return m
}
