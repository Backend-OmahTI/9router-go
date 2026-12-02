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

// ComboSpec declares a single combo the gateway builds from the upstream's live
// model catalog, ordered cheapest first. It exists so a shared deployment can
// expose one friendly model name (e.g. "tes") that always routes to the
// least-expensive capable model without the operator hand-maintaining the list.
type ComboSpec struct {
	// Name is the bare model id clients send, e.g. "tes".
	Name string `json:"name"`
	// Strategy is the combo routing strategy. "cascade" ranks members cheapest
	// first and escalates on failure, which is the "always cheapest" behaviour;
	// it is the default when empty.
	Strategy string `json:"strategy,omitempty"`
	// PerFamily keeps one (cheapest) provider per model family so the combo
	// offers variety (Claude, GPT, Gemini, DeepSeek, …) instead of a dozen
	// near-identical resellers of the same cheapest model. Default true.
	PerFamily *bool `json:"perFamily,omitempty"`
	// MaxModels caps how many members land in the combo. 0 = no cap.
	MaxModels int `json:"maxModels,omitempty"`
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

// pricedModel is one candidate combo member with its blended price.
type pricedModel struct {
	id    string
	fam   string
	price float64
	known bool
}

// ProvisionCombo builds (idempotently) the combo named spec.Name from the
// upstream's live /v1/models catalog, ordered cheapest first. It is a no-op when
// a combo of that name already exists, so a redeploy never rewrites a combo an
// operator has since edited by hand.
func ProvisionCombo(ctx context.Context, repo *db.Repo, spec ComboSpec, up UpstreamSpec) error {
	if repo == nil {
		return errors.New("bootstrap: nil repo")
	}
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		return errors.New("bootstrap: combo name is required")
	}
	if err := ValidateUpstreamSpec(up); err != nil {
		return fmt.Errorf("bootstrap: combo needs a valid upstream: %w", err)
	}
	existing, err := repo.GetComboByName(name)
	if err != nil {
		return fmt.Errorf("bootstrap: read combo %q: %w", name, err)
	}
	if existing != nil {
		log.Info("bootstrap", "combo already exists; leaving it untouched", "name", name)
		return nil
	}

	cat, err := fetchUpstreamModels(ctx, up.BaseURL, up.APIKey)
	if err != nil {
		return fmt.Errorf("bootstrap: fetch upstream models: %w", err)
	}
	perFamily := boolOr(spec.PerFamily, true)
	members := selectComboMembers(cat, up.Prefix, perFamily, spec.MaxModels)
	if len(members) == 0 {
		return errors.New("bootstrap: upstream returned no usable models for the combo")
	}
	strategy := strings.TrimSpace(spec.Strategy)
	if strategy == "" {
		strategy = "cascade"
	}
	modelsJSON, err := json.Marshal(members)
	if err != nil {
		return fmt.Errorf("bootstrap: encode combo models: %w", err)
	}
	if err := repo.CreateCombo(uuid.New().String(), name, "", string(modelsJSON), strategy, ""); err != nil {
		return fmt.Errorf("bootstrap: create combo %q: %w", name, err)
	}
	log.Info("bootstrap", "combo created", "name", name, "strategy", strategy, "members", len(members))
	return nil
}

// selectComboMembers turns the upstream catalog into combo member ids ordered
// cheapest first, each prefixed with the node prefix ("<prefix>/<model>").
func selectComboMembers(cat []inferModel, prefix string, perFamily bool, max int) []string {
	items := make([]pricedModel, 0, len(cat))
	for _, m := range cat {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		items = append(items, pricedModel{
			id:    id,
			fam:   modelFamily(id),
			price: m.Pricing.MinAskIn + m.Pricing.MinAskOut,
			known: m.Pricing.MinAskIn > 0 || m.Pricing.MinAskOut > 0,
		})
	}

	chosen := items
	if perFamily {
		best := make(map[string]pricedModel, len(items))
		for _, it := range items {
			if cur, ok := best[it.fam]; !ok || cheaper(it, cur) {
				best[it.fam] = it
			}
		}
		chosen = make([]pricedModel, 0, len(best))
		for _, it := range best {
			chosen = append(chosen, it)
		}
	}

	sort.SliceStable(chosen, func(i, j int) bool { return cheaper(chosen[i], chosen[j]) })
	if max > 0 && len(chosen) > max {
		chosen = chosen[:max]
	}
	out := make([]string, 0, len(chosen))
	for _, it := range chosen {
		out = append(out, prefix+"/"+it.id)
	}
	return out
}

// cheaper reports whether a should rank before b: priced before unpriced, then
// lower blended price first, then id for a stable tiebreak.
func cheaper(a, b pricedModel) bool {
	if a.known != b.known {
		return a.known
	}
	if a.known && a.price != b.price {
		return a.price < b.price
	}
	return a.id < b.id
}

// modelFamily reduces an upstream model id to a family key that collapses the
// same model sold by different providers into one group, so perFamily picks a
// single cheapest reseller. It lowercases and treats '.', '_' and '-' as equal,
// which is what folds "az/DeepSeek-V4.1-Flash" and "cb/deepseek-v4.1-flash"
// (same model, different providers) together, and "claude-haiku-5.5" (kiro)
// with "claude-haiku-5-5" (cc).
func modelFamily(id string) string {
	base := id
	if i := strings.LastIndex(id, "/"); i >= 0 {
		base = id[i+1:]
	}
	base = strings.ToLower(base)
	return strings.NewReplacer(".", "-", "_", "-").Replace(base)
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
