package bootstrap

import (
	"testing"
)

func TestBuildCheapestMembersOrdersByPrice(t *testing.T) {
	cat := []inferModel{
		mkModel("az/DeepSeek-V4.1-Flash", 0.0003, 0.0012), // cheapest
		mkModel("cb/deepseek-v4.1-flash", 0.00675, 0.027),
		mkModel("alicn/deepseek-v4.1-flash", 0.015, 0.06),
		mkModel("deepseek-v4.1-flash", 0, 0), // bare alias -> skipped
	}
	got := buildCheapestMembers(cat, "inferhub", []string{"deepseek-v4.1-flash"})

	want := []string{
		"inferhub/az/DeepSeek-V4.1-Flash",
		"inferhub/cb/deepseek-v4.1-flash",
		"inferhub/alicn/deepseek-v4.1-flash",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d members %v, want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("member[%d] = %q, want %q (full %v)", i, got[i], want[i], got)
		}
	}
}

func TestBuildCheapestMembersNormalizesCaseAndPunctuation(t *testing.T) {
	// "DeepSeek-V4.1-Flash" (az) and "deepseek-v4.1-flash" (cb) are the same model.
	cat := []inferModel{
		mkModel("az/DeepSeek-V4.1-Flash", 0.0003, 0.0012),
		mkModel("cb/deepseek-v4.1-flash", 0.00675, 0.027),
	}
	got := buildCheapestMembers(cat, "inferhub", []string{"deepseek-v4.1-flash"})
	if len(got) != 2 {
		t.Fatalf("expected both provider variants folded together, got %v", got)
	}
	if got[0] != "inferhub/az/DeepSeek-V4.1-Flash" {
		t.Errorf("cheapest must lead, got %v", got)
	}
}

func TestBuildCheapestMembersUnpricedLast(t *testing.T) {
	cat := []inferModel{
		mkModel("ag/mystery", 0, 0),
		mkModel("az/gpt-6.2-astra", 0.008, 0.04),
	}
	got := buildCheapestMembers(cat, "inferhub", []string{"gpt-6.2-astra"})
	if len(got) != 1 || got[0] != "inferhub/az/gpt-6.2-astra" {
		t.Errorf("only the priced variant of the target should appear, got %v", got)
	}
}

func TestComboNameFor(t *testing.T) {
	if got := comboNameFor(ComboSpec{Name: "tes"}, []string{"x"}, "inferhub"); got != "tes" {
		t.Errorf("explicit name = %q, want tes", got)
	}
	if got := comboNameFor(ComboSpec{}, []string{"deepseek-v4.1-flash"}, "inferhub"); got != "deepseek-v4.1-flash" {
		t.Errorf("single-model derived name = %q", got)
	}
	if got := comboNameFor(ComboSpec{}, []string{"a", "b"}, "inferhub"); got != "inferhub" {
		t.Errorf("multi-model derived name = %q, want prefix", got)
	}
}

func TestParseCombos(t *testing.T) {
	arr, ok := parseCombos(`[{"name":"deepseek-v4.1-flash","models":["deepseek-v4.1-flash"]}]`)
	if !ok || len(arr) != 1 || arr[0].Name != "deepseek-v4.1-flash" {
		t.Fatalf("array form: %+v ok=%v", arr, ok)
	}
	obj, ok := parseCombos(`{"combos":[{"name":"x","models":["y"]}]}`)
	if !ok || len(obj) != 1 || obj[0].Name != "x" {
		t.Fatalf("object form: %+v ok=%v", obj, ok)
	}
	if _, ok := parseCombos(`{bad`); ok {
		t.Errorf("malformed JSON must report ok=false")
	}
	if _, ok := parseCombos(``); ok {
		t.Errorf("empty must report ok=false")
	}
}

func mkModel(id string, in, out float64) inferModel {
	var m inferModel
	m.ID = id
	m.Pricing.MinAskIn = in
	m.Pricing.MinAskOut = out
	return m
}
