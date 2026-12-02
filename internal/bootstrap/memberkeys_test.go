package bootstrap

import (
	"context"
	"testing"

	"9router/proxy/internal/db"
	"9router/proxy/internal/models"
)

func TestParseUSDtoMicros(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    int64
		wantErr bool
	}{
		{name: "whole dollars", in: "16", want: 16_000_000},
		{name: "dollar sign and decimals", in: "$3.236", want: 3_236_000},
		{name: "underscores stripped", in: "1_000.50", want: 1_000_500_000},
		{name: "empty is zero", in: "", want: 0},
		{name: "leading dot", in: ".5", want: 500_000},
		{name: "six decimals exact", in: "0.000001", want: 1},
		{name: "round half up on 7th", in: "0.0000005", want: 1},
		{name: "round down on 7th below 5", in: "0.0000004", want: 0},
		{name: "negative rejected", in: "-1", wantErr: true},
		{name: "non-numeric rejected", in: "abc", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseUSDtoMicros(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseUSDtoMicros(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("parseUSDtoMicros(%q) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

func TestNormalizePeriod(t *testing.T) {
	tests := []struct{ in, want string }{
		{"daily", "daily"},
		{"Weekly", "weekly"},
		{"MONTHLY", "monthly"},
		{"total", "total"},
		{"", "total"},
		{"nonsense", "total"}, // a typo must not grant a recurring refill
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := normalizePeriod(tt.in); got != tt.want {
				t.Errorf("normalizePeriod(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// fakeStore is an in-memory KeyStore for the provisioner tests.
type fakeStore struct {
	keys        []*models.APIKey
	created     []db.CreateApiKeyParams
	budgets     map[string]int64
	allowlists  map[string][]string
	createErr   error
	budgetErr   error
	allowlistEr error
}

func (f *fakeStore) GetApiKeys() ([]*models.APIKey, error) { return f.keys, nil }

func (f *fakeStore) CreateApiKeyWithLimits(_ context.Context, p db.CreateApiKeyParams) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.created = append(f.created, p)
	n := p.Name
	f.keys = append(f.keys, &models.APIKey{ID: p.ID, Key: p.Key, Name: &n})
	return nil
}

func (f *fakeStore) SetApiKeyPeriodBudget(keyID string, micros, _ int64, _ string, _ int, _ bool) error {
	if f.budgetErr != nil {
		return f.budgetErr
	}
	f.budgets[keyID] = micros
	return nil
}

func (f *fakeStore) SetAllowedModels(id string, models []string) error {
	if f.allowlistEr != nil {
		return f.allowlistEr
	}
	f.allowlists[id] = models
	return nil
}

func TestProvisionMembers(t *testing.T) {
	existingName := "Bimo"
	store := &fakeStore{
		keys:       []*models.APIKey{{ID: "existing", Name: &existingName}},
		budgets:    map[string]int64{},
		allowlists: map[string][]string{},
	}
	hard := true
	specs := []MemberSpec{
		{Name: "Aliya", BudgetUSD: "3.236", Period: "total", HardCutoff: &hard, AllowedModels: []string{"claude-opus-5-5"}},
		{Name: "Bimo", BudgetUSD: "3.236", AllowedModels: []string{"gpt-6.2-astra"}}, // already exists -> reconciled
		{Name: "", BudgetUSD: "1"},      // blank name -> skipped
		{Name: "Rafa", BudgetUSD: "-5"}, // bad budget -> skipped
	}

	results, err := ProvisionMembers(context.Background(), store, specs)
	if err != nil {
		t.Fatalf("ProvisionMembers returned error: %v", err)
	}
	if len(results) != 4 {
		t.Fatalf("got %d results, want 4", len(results))
	}

	if !results[0].Created {
		t.Errorf("Aliya should be created, got %+v", results[0])
	}
	if results[0].Secret == "" {
		t.Errorf("Aliya should carry a generated secret")
	}
	if got := store.budgets[results[0].KeyID]; got != 3_236_000 {
		t.Errorf("Aliya budget = %d, want 3236000", got)
	}
	if len(store.allowlists[results[0].KeyID]) != 1 {
		t.Errorf("Aliya allowlist not written")
	}

	if !results[1].Updated || results[1].Created {
		t.Errorf("Bimo should be reconciled (existing key), got %+v", results[1])
	}
	if len(store.allowlists[results[1].KeyID]) != 1 {
		t.Errorf("Bimo allowlist should be re-applied on reconcile")
	}
	if !results[2].Skipped {
		t.Errorf("blank name should be skipped, got %+v", results[2])
	}
	if !results[3].Skipped {
		t.Errorf("negative budget should be skipped, got %+v", results[3])
	}
}

func TestProvisionMembersDeterministicKey(t *testing.T) {
	store := &fakeStore{budgets: map[string]int64{}, allowlists: map[string][]string{}}
	specs := []MemberSpec{{Name: "Adit", Key: "sk-fixed-secret-value-1234567890", BudgetUSD: "1"}}
	results, err := ProvisionMembers(context.Background(), store, specs)
	if err != nil {
		t.Fatalf("ProvisionMembers: %v", err)
	}
	if results[0].Secret != "" {
		t.Errorf("an explicit key must not be echoed as a generated secret")
	}
	if store.created[0].Key != "sk-fixed-secret-value-1234567890" {
		t.Errorf("stored key = %q, want the explicit value", store.created[0].Key)
	}
}

func TestParseMembers(t *testing.T) {
	arr, err := parseMembers(`[{"name":"A"},{"name":"B"}]`)
	if err != nil || len(arr) != 2 {
		t.Fatalf("array form: got %d specs, err %v", len(arr), err)
	}
	obj, err := parseMembers(`{"members":[{"name":"C"}]}`)
	if err != nil || len(obj) != 1 || obj[0].Name != "C" {
		t.Fatalf("object form: got %+v, err %v", obj, err)
	}
	if _, err := parseMembers(`{"nope":true}`); err == nil {
		t.Errorf("expected an error for a manifest without members")
	}
}
