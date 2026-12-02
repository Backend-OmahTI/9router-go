package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"9router/proxy/internal/db"
	"9router/proxy/internal/log"
)

// ComboSpec declares a combo the gateway builds from the upstream's live model
// catalog, ordered cheapest first. It exists so a shared deployment can expose a
// friendly model name that always routes to the least-expensive provider of that
// model, without the operator hand-maintaining the member list.
//
// The members are chosen from whatever the upstream currently sells and priced
// from its live catalog, so the combo tracks the market: today "deepseek-v4.1-flash"
// may start at one provider, tomorrow at another — the order is rebuilt from the
// prices in force when it is (re)provisioned.
type ComboSpec struct {
	// Name is the combo name clients send. Empty means "derive it": a single
	// model uses that model id; several models use the node prefix.
	Name string `json:"name,omitempty"`
	// Models is the list of model ids (bare, as the upstream names them, e.g.
	// "deepseek-v4.1-flash", "gpt-6.2-astra") this combo covers. Every provider
	// selling a model is a member, ordered cheapest first; the combo escalates
	// down that list on failure.
	Models []string `json:"models"`
	// Strategy is the combo routing strategy. "fallback" (the default) walks the
	// member list in order — so with cheapest-first members it tries the cheapest
	// and escalates on failure.
	Strategy string `json:"strategy,omitempty"`
}

// inferModel is the subset of the upstream /v1/models entry the combo builder
// needs: the model id and its minimum ask (the cheapest current price).
type inferModel struct {
	ID      string `json:"id"`
	Pricing struct {
		MinAskIn  float64 `json:"min_ask_in"`
		MinAskOut float64 `json:"min_ask_out"`
	} `json:"pricing"`
}

// ProvisionCombos builds or refreshes every combo in specs from the upstream's
// live catalog. Safe to call repeatedly: an existing combo of the same name is
// UPDATED (members re-ordered by current price, strategy re-applied) rather than
// left stale or duplicated. That is what lets a periodic refresh keep the
// "cheapest" choice correct as prices move.
func ProvisionCombos(ctx context.Context, repo *db.Repo, specs []ComboSpec, up UpstreamSpec) error {
	if repo == nil {
		return errors.New("bootstrap: nil repo")
	}
	if err := ValidateUpstreamSpec(up); err != nil {
		return fmt.Errorf("bootstrap: combos need a valid upstream: %w", err)
	}
	if len(specs) == 0 {
		return nil
	}
	cat, err := fetchUpstreamModels(ctx, up.BaseURL, up.APIKey)
	if err != nil {
		return fmt.Errorf("bootstrap: fetch upstream models: %w", err)
	}
	for _, spec := range specs {
		if err := applyCombo(repo, spec, up, cat); err != nil {
			// One bad combo must not stop the others.
			log.Error("bootstrap", "provision combo failed", "spec", spec.Name, "error", err)
			continue
		}
	}
	return nil
}

// applyCombo builds one combo's members from the catalog and creates or updates
// it. Members are every concrete provider variant of each requested model,
// cheapest first; the auto-route bare entry (an id with no provider prefix) is
// skipped because it is an alias, not a seller.
func applyCombo(repo *db.Repo, spec ComboSpec, up UpstreamSpec, cat []inferModel) error {
	targets := make([]string, 0, len(spec.Models))
	for _, m := range spec.Models {
		if t := strings.TrimSpace(m); t != "" {
			targets = append(targets, t)
		}
	}
	if len(targets) == 0 {
		return errors.New("combo has no models")
	}
	members := buildCheapestMembers(cat, up.Prefix, targets)
	if len(members) == 0 {
		return fmt.Errorf("no upstream providers found for %v", targets)
	}
	name := comboNameFor(spec, targets, up.Prefix)
	strategy := strings.TrimSpace(spec.Strategy)
	if strategy == "" {
		strategy = "fallback"
	}
	modelsJSON, err := json.Marshal(members)
	if err != nil {
		return fmt.Errorf("encode members: %w", err)
	}

	existing, err := repo.GetComboByName(name)
	if err != nil {
		return fmt.Errorf("read combo %q: %w", name, err)
	}
	if existing == nil {
		if err := repo.CreateCombo(uuid.New().String(), name, "", string(modelsJSON), strategy, ""); err != nil {
			return fmt.Errorf("create combo %q: %w", name, err)
		}
		log.Info("bootstrap", "combo created", "name", name, "strategy", strategy, "members", len(members), "cheapest", members[0])
		return nil
	}
	// Refresh: keep the operator's kind/custom prompt, rewrite the ordered members
	// and the strategy. Idempotent when the order has not changed.
	kind := ""
	if existing.Kind != nil {
		kind = *existing.Kind
	}
	if err := repo.UpdateCombo(existing.ID, name, kind, string(modelsJSON), strategy, existing.CustomPrompt); err != nil {
		return fmt.Errorf("update combo %q: %w", name, err)
	}
	log.Info("bootstrap", "combo refreshed", "name", name, "members", len(members), "cheapest", members[0])
	return nil
}

// buildCheapestMembers returns "<prefix>/<provider>/<model>" entries for every
// concrete provider of each requested model, cheapest blended price first. Models
// are emitted in the requested order; within a model the providers are sorted
// cheapest→priciest (unpriced last). Matching is case/./_/-insensitive so
// "az/DeepSeek-V4.1-Flash" and "cb/deepseek-v4.1-flash" are recognised as the
// same model.
func buildCheapestMembers(cat []inferModel, prefix string, targets []string) []string {
	groups := make(map[string][]inferModel, len(cat))
	for _, m := range cat {
		id := strings.TrimSpace(m.ID)
		if id == "" || !strings.Contains(id, "/") {
			// A bare id with no provider prefix is the auto-route alias, not a
			// concrete seller — skip it so we only list real providers.
			continue
		}
		bare := id[strings.LastIndex(id, "/")+1:]
		key := normalizeModelKey(bare)
		groups[key] = append(groups[key], m)
	}

	out := make([]string, 0, len(targets)*2)
	for _, target := range targets {
		variants := groups[normalizeModelKey(target)]
		if len(variants) == 0 {
			continue
		}
		sort.SliceStable(variants, func(i, j int) bool { return cheaperModel(variants[i], variants[j]) })
		for _, v := range variants {
			out = append(out, prefix+"/"+strings.TrimSpace(v.ID))
		}
	}
	return out
}

// cheaperModel reports whether a should rank before b: priced before unpriced,
// then lower blended price (min ask in + min ask out) first, then id for a stable
// tiebreak.
func cheaperModel(a, b inferModel) bool {
	ak := a.Pricing.MinAskIn > 0 || a.Pricing.MinAskOut > 0
	bk := b.Pricing.MinAskIn > 0 || b.Pricing.MinAskOut > 0
	if ak != bk {
		return ak
	}
	if ak {
		ap := a.Pricing.MinAskIn + a.Pricing.MinAskOut
		bp := b.Pricing.MinAskIn + b.Pricing.MinAskOut
		if ap != bp {
			return ap < bp
		}
	}
	return a.ID < b.ID
}

// normalizeModelKey folds a bare model id to a comparison key: lowercase, and
// '.', '_' and '-' treated as equal. It is what lets the catalogue's
// "DeepSeek-V4.1-Flash" match a spec's "deepseek-v4.1-flash".
func normalizeModelKey(s string) string {
	return strings.NewReplacer(".", "-", "_", "-").Replace(strings.ToLower(strings.TrimSpace(s)))
}

// comboNameFor resolves the combo name: an explicit spec.Name wins, otherwise a
// single-model spec uses that model id (so "deepseek-v4.1-flash" names itself)
// and a multi-model spec uses the node prefix.
func comboNameFor(spec ComboSpec, targets []string, prefix string) string {
	if n := strings.TrimSpace(spec.Name); n != "" {
		return n
	}
	if len(targets) == 1 {
		return targets[0]
	}
	return prefix
}

// fetchUpstreamModels GETs <baseURL>/models with the upstream key and decodes the
// OpenAI-style catalog. The response is bounded (2 MiB) and timed out so a slow
// or hostile upstream cannot stall the boot.
func fetchUpstreamModels(ctx context.Context, baseURL, apiKey string) ([]inferModel, error) {
	url := strings.TrimRight(baseURL, "/") + "/models"
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	var body struct {
		Data []inferModel `json:"data"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 2<<20))
	if err := dec.Decode(&body); err != nil {
		return nil, err
	}
	return body.Data, nil
}
