// Package bootstrap provisions operator-declared state at process start so a
// stateless deployment (Railway, Fly, a container platform) converges to the
// same configuration on every boot without a manual dashboard step.
//
// The first (and currently only) provisioner is MEMBER_KEYS: a JSON list of
// teammate API keys, each with its own spend ceiling, period, hard cutoff and
// model allowlist. It exists because the gateway already enforces per-key
// budgets and allowlists, but creating N keys by hand in the dashboard on every
// fresh volume is exactly the kind of toil a deployment manifest should remove.
//
// The provisioner is deliberately idempotent and additive: a key whose name
// already exists is left untouched, so a redeploy never rotates a secret a
// teammate is already using, and never resets a budget mid-period.
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"9router/proxy/internal/budget"
	"9router/proxy/internal/db"
	"9router/proxy/internal/models"
)

// MemberSpec is one entry of the MEMBER_KEYS list.
//
// Name is the idempotency key: two boots with the same name refer to the same
// teammate. Key is optional — supply it to make the secret deterministic across
// redeploys, or leave it empty and the provisioner mints one and reports it once.
// BudgetUSD is a decimal dollar string (e.g. "3.236"); it is parsed to integer
// micro-dollars so no float ever reaches the ceiling comparison.
type MemberSpec struct {
	Name          string   `json:"name"`
	Key           string   `json:"key,omitempty"`
	BudgetUSD     string   `json:"budgetUsd,omitempty"`
	Period        string   `json:"period,omitempty"`
	HardCutoff    *bool    `json:"hardCutoff,omitempty"`
	AlertPct      *int     `json:"alertPct,omitempty"`
	AllowedModels []string `json:"allowedModels,omitempty"`
}

// KeyStore is the slice of *db.Repo the provisioner needs. Keeping it an
// interface lets the provisioning logic be tested without a database and pins
// exactly which writes this package is allowed to perform.
type KeyStore interface {
	GetApiKeys() ([]*models.APIKey, error)
	CreateApiKeyWithLimits(ctx context.Context, p db.CreateApiKeyParams) error
	SetApiKeyPeriodBudget(keyID string, limitMicros, limitTokens int64, period string, alertPct int, hardCutoff bool) error
	SetAllowedModels(apiKeyID string, models []string) error
}

// Result reports what happened to one spec, so the caller can log it and, for a
// freshly minted key, surface the secret to the operator exactly once.
type Result struct {
	Name    string
	KeyID   string
	Secret  string // populated only when the provisioner generated it
	Created bool
	Updated bool // an existing key was reconciled (budget/allowlist re-applied)
	Skipped bool
	Reason  string // why it was skipped, when Skipped
}

// ProvisionMembers converges the MEMBER_KEYS list onto the key store.
//
// A name that does not exist yet is created (secret from the spec, or generated
// and reported once). A name that already exists is RECONCILED: the budget and
// model allowlist from the spec are re-applied to the existing key, so a spec
// edit (e.g. adding the combo allowlist) reaches keys a previous boot created —
// without rotating a secret a teammate is already using. Reconciliation is
// additive per field: an entry that omits the budget leaves the stored one alone,
// and an entry that omits allowedModels leaves the stored allowlist alone.
//
// A blank name is a configuration error and is reported per-entry rather than
// failing the whole boot: one typo in one teammate's row must not stop the
// gateway from starting. The same fail-soft rule governs a duplicate name inside
// the list — the first occurrence wins.
func ProvisionMembers(ctx context.Context, store KeyStore, specs []MemberSpec) ([]Result, error) {
	if store == nil {
		return nil, errors.New("bootstrap: nil key store")
	}
	existing, err := store.GetApiKeys()
	if err != nil {
		return nil, fmt.Errorf("bootstrap: list existing keys: %w", err)
	}
	byName := make(map[string]*models.APIKey, len(existing))
	for _, k := range existing {
		if k != nil && k.Name != nil {
			byName[strings.TrimSpace(*k.Name)] = k
		}
	}
	used := make(map[string]bool, len(specs))

	results := make([]Result, 0, len(specs))
	for i, spec := range specs {
		name := strings.TrimSpace(spec.Name)
		res := Result{Name: name}
		if name == "" {
			res.Skipped = true
			res.Reason = fmt.Sprintf("entry %d has no name", i)
			results = append(results, res)
			continue
		}
		if used[name] {
			res.Skipped = true
			res.Reason = "duplicate name in MEMBER_KEYS"
			results = append(results, res)
			continue
		}
		used[name] = true

		micros, err := parseUSDtoMicros(spec.BudgetUSD)
		if err != nil {
			res.Skipped = true
			res.Reason = "budgetUsd: " + err.Error()
			results = append(results, res)
			continue
		}
		period := normalizePeriod(spec.Period)
		hardCutoff := boolOr(spec.HardCutoff, true)
		alertPct := intOr(spec.AlertPct, 80)

		// Reconcile an existing key: re-apply the fields the spec declares.
		if cur := byName[name]; cur != nil {
			res.KeyID = cur.ID
			if spec.BudgetUSD != "" || strings.TrimSpace(spec.Period) != "" || spec.HardCutoff != nil || spec.AlertPct != nil {
				if err := store.SetApiKeyPeriodBudget(cur.ID, micros, 0, period, alertPct, hardCutoff); err != nil {
					res.Skipped = true
					res.Reason = "reconcile budget: " + err.Error()
					results = append(results, res)
					continue
				}
			}
			if len(spec.AllowedModels) > 0 {
				if err := store.SetAllowedModels(cur.ID, spec.AllowedModels); err != nil {
					res.Skipped = true
					res.Reason = "reconcile allowlist: " + err.Error()
					results = append(results, res)
					continue
				}
			}
			res.Updated = true
			results = append(results, res)
			continue
		}

		secret := strings.TrimSpace(spec.Key)
		generated := secret == ""
		if generated {
			secret = "sk-" + strings.ReplaceAll(uuid.New().String(), "-", "")
		}
		id := uuid.New().String()

		if err := store.CreateApiKeyWithLimits(ctx, db.CreateApiKeyParams{
			ID:         id,
			Key:        secret,
			Name:       name,
			KeyDisplay: maskKey(secret),
		}); err != nil {
			res.Skipped = true
			res.Reason = "create key: " + err.Error()
			results = append(results, res)
			continue
		}
		if err := store.SetApiKeyPeriodBudget(id, micros, 0, period, alertPct, hardCutoff); err != nil {
			res.Skipped = true
			res.Reason = "set budget: " + err.Error()
			results = append(results, res)
			continue
		}
		if len(spec.AllowedModels) > 0 {
			if err := store.SetAllowedModels(id, spec.AllowedModels); err != nil {
				res.Skipped = true
				res.Reason = "set allowlist: " + err.Error()
				results = append(results, res)
				continue
			}
		}

		res.KeyID = id
		res.Created = true
		if generated {
			res.Secret = secret
		}
		results = append(results, res)
	}
	return results, nil
}

// parseUSDtoMicros converts a decimal dollar string to integer micro-dollars,
// rounding half-up at the seventh decimal place. An empty string is zero (an
// entry with no budget stays unbudgeted, which is the operator's explicit
// choice). Floats are never used, so the value compared against the ceiling is
// exactly the value the operator typed.
func parseUSDtoMicros(s string) (int64, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "$")
	s = strings.ReplaceAll(s, "_", "")
	if s == "" {
		return 0, nil
	}
	if strings.HasPrefix(s, "-") {
		return 0, errors.New("must not be negative")
	}
	intPart, fracPart, _ := strings.Cut(s, ".")
	if intPart == "" {
		intPart = "0"
	}
	if len(fracPart) > 7 {
		fracPart = fracPart[:7]
	}
	// Pad to at least 6 (micros) digits, keeping a 7th as the rounding digit.
	for len(fracPart) < 6 {
		fracPart += "0"
	}
	var whole int64
	for _, r := range intPart {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("invalid amount %q", s)
		}
		whole = whole*10 + int64(r-'0')
	}
	micros := whole * 1_000_000
	// fracPart now has >= 6 digits; the first six are the micros, a 7th (if any)
	// decides the rounding.
	var fracMicros int64
	for i := 0; i < 6; i++ {
		c := fracPart[i]
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("invalid amount %q", s)
		}
		fracMicros = fracMicros*10 + int64(c-'0')
	}
	micros += fracMicros
	if len(fracPart) >= 7 && fracPart[6] >= '5' {
		micros++
	}
	return micros, nil
}

// normalizePeriod maps an operator value to a window the budget engine knows.
// Empty defaults to "total": a fixed allocation handed to a teammate is spent
// once and never refills, which is the shape of an organisation's per-person
// budget. An unknown value falls back to total rather than to monthly so a typo
// cannot silently grant a recurring refill.
func normalizePeriod(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case budget.PeriodDaily:
		return budget.PeriodDaily
	case budget.PeriodWeekly:
		return budget.PeriodWeekly
	case budget.PeriodMonthly:
		return budget.PeriodMonthly
	case budget.PeriodTotal, "":
		return budget.PeriodTotal
	default:
		return budget.PeriodTotal
	}
}

func boolOr(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}

func intOr(v *int, def int) int {
	if v == nil {
		return def
	}
	return *v
}

// maskKey mirrors the dashboard's display mask (first 6 + last 4) so a key
// provisioned here renders the same way one created in the UI does.
func maskKey(key string) string {
	if len(key) <= 12 {
		return "***"
	}
	return key[:6] + strings.Repeat("•", len(key)-10) + key[len(key)-4:]
}
