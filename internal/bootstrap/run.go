package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"9router/proxy/internal/db"
	"9router/proxy/internal/log"
)

// Environment variables this provisioner reads. They are deliberately plain
// env (not a config file) so a container platform's variable editor is the
// whole interface: paste one JSON blob, redeploy, done.
const (
	// EnvUpstream is the JSON UpstreamSpec for the compatible upstream node.
	EnvUpstream = "INFERHUB_UPSTREAM"
	// EnvMembers is the JSON array of MemberSpec the gateway provisions.
	EnvMembers = "MEMBER_KEYS"
	// EnvCombos is the JSON array of ComboSpec. Each combo's members are the
	// providers of the listed models, ordered cheapest-first from the upstream's
	// live catalog.
	EnvCombos = "CURATED_COMBOS"
	// EnvComboRefreshMinutes is how often (minutes) the combos are rebuilt from
	// the live catalog so the "cheapest" choice tracks price changes. 0 or unset
	// keeps the boot-time order (no periodic refresh).
	EnvComboRefreshMinutes = "COMBO_REFRESH_MINUTES"
)

// defaultComboRefresh is used when EnvComboRefreshMinutes is set but unparseable
// or non-positive, so a typo cannot silently disable the refresh the operator
// asked for.
const defaultComboRefresh = 15 * time.Minute

// RunFromEnv provisions the upstream node, member keys and combos declared in the
// environment. It is a no-op when the corresponding variable is unset, so an
// install that manages everything through the dashboard is unaffected.
//
// Fail-soft on purpose: a malformed blob is logged and skipped rather than
// crashing the boot. A gateway that starts without its seed keys is a
// recoverable annoyance; a gateway that refuses to start because of one typo in
// a teammate's budget is an outage.
func RunFromEnv(ctx context.Context, repo *db.Repo) {
	if repo == nil {
		return
	}
	var upstream UpstreamSpec
	haveUpstream := false
	if raw := strings.TrimSpace(os.Getenv(EnvUpstream)); raw != "" {
		if err := json.Unmarshal([]byte(raw), &upstream); err != nil {
			log.Error("bootstrap", "INFERHUB_UPSTREAM is not valid JSON; skipping", "error", err)
		} else if nc, cc, err := ProvisionUpstream(ctx, repo, upstream); err != nil {
			log.Error("bootstrap", "provision upstream failed", "error", err)
		} else {
			haveUpstream = true
			log.Info("bootstrap", "upstream ready", "prefix", upstream.Prefix, "nodeCreated", nc, "connectionCreated", cc)
		}
	}
	if raw := strings.TrimSpace(os.Getenv(EnvMembers)); raw != "" {
		specs, err := parseMembers(raw)
		if err != nil {
			log.Error("bootstrap", "MEMBER_KEYS is not valid JSON; skipping", "error", err)
		} else if results, err := ProvisionMembers(ctx, repo, specs); err != nil {
			log.Error("bootstrap", "provision members failed", "error", err)
		} else {
			for _, r := range results {
				switch {
				case r.Created:
					// The generated secret is shown exactly once, here, in the
					// boot log. An operator who needs to hand it to a teammate
					// either reads it now or sets an explicit `key` in the spec.
					log.Info("bootstrap", "member key created", "name", r.Name, "id", r.KeyID, "secret", r.Secret)
				case r.Updated:
					log.Info("bootstrap", "member key reconciled (budget/allowlist re-applied)", "name", r.Name, "id", r.KeyID)
				case r.Skipped:
					log.Info("bootstrap", "member key skipped", "name", r.Name, "reason", r.Reason)
				}
			}
		}
	}

	combos, combosOK := parseCombos(os.Getenv(EnvCombos))
	if len(combos) > 0 && !haveUpstream {
		log.Error("bootstrap", "CURATED_COMBOS needs INFERHUB_UPSTREAM to build from; skipping")
	} else if len(combos) > 0 && combosOK {
		if err := ProvisionCombos(ctx, repo, combos, upstream); err != nil {
			log.Error("bootstrap", "provision combos failed", "error", err)
		}
		startComboRefresh(ctx, repo, combos, upstream)
	}
}

// startComboRefresh launches the periodic rebuild of the curated combos so the
// cheapest-first order follows live prices. It is a no-op unless
// COMBO_REFRESH_MINUTES is set to a positive number. The goroutine stops when ctx
// is cancelled (the process shutdown context), so it has a deterministic
// lifecycle.
func startComboRefresh(ctx context.Context, repo *db.Repo, combos []ComboSpec, up UpstreamSpec) {
	raw := strings.TrimSpace(os.Getenv(EnvComboRefreshMinutes))
	if raw == "" {
		return
	}
	interval := defaultComboRefresh
	if n, err := strconv.Atoi(raw); err == nil && n > 0 {
		interval = time.Duration(n) * time.Minute
	} else {
		log.Warn("bootstrap", "COMBO_REFRESH_MINUTES invalid; using default", "raw", raw, "default", defaultComboRefresh.String())
	}
	log.Info("bootstrap", "combo refresh loop started", "interval", interval.String(), "combos", len(combos))
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// A fresh context per pass so one slow fetch cannot wedge the loop
				// forever; ProvisionCombos already bounds its own HTTP call.
				if err := ProvisionCombos(ctx, repo, combos, up); err != nil {
					log.Warn("bootstrap", "combo refresh pass failed", "error", err)
				}
			}
		}
	}()
}

// parseCombos decodes CURATED_COMBOS, accepting either a JSON array of ComboSpec
// or an object with a "combos" array. A malformed value is reported and yields
// (nil, false) so the caller skips provisioning rather than acting on garbage.
func parseCombos(raw string) ([]ComboSpec, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false
	}
	if strings.HasPrefix(raw, "[") {
		var specs []ComboSpec
		if err := json.Unmarshal([]byte(raw), &specs); err != nil {
			log.Error("bootstrap", "CURATED_COMBOS is not valid JSON; skipping", "error", err)
			return nil, false
		}
		return specs, true
	}
	var wrapper struct {
		Combos []ComboSpec `json:"combos"`
	}
	if err := json.Unmarshal([]byte(raw), &wrapper); err != nil || wrapper.Combos == nil {
		log.Error("bootstrap", "CURATED_COMBOS must be a JSON array or {\"combos\": [...]}; skipping", "error", err)
		return nil, false
	}
	return wrapper.Combos, true
}

// parseMembers accepts either a JSON array of MemberSpec or an object with a
// "members" array, so an operator can paste a bare list or a small manifest.
func parseMembers(raw string) ([]MemberSpec, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "[") {
		var specs []MemberSpec
		if err := json.Unmarshal([]byte(trimmed), &specs); err != nil {
			return nil, err
		}
		return specs, nil
	}
	var wrapper struct {
		Members []MemberSpec `json:"members"`
	}
	if err := json.Unmarshal([]byte(trimmed), &wrapper); err != nil {
		return nil, err
	}
	if wrapper.Members == nil {
		return nil, errors.New("expected a JSON array or {\"members\": [...]}")
	}
	return wrapper.Members, nil
}

// DefaultUpstreamPrefix is exported so the docs and a sanity test can name the
// prefix the reference deployment publishes its models under.
const DefaultUpstreamPrefix = "inferhub"

// ValidateUpstreamSpec is a small helper for callers (and tests) that want the
// same checks ProvisionUpstream applies without touching a database.
func ValidateUpstreamSpec(u UpstreamSpec) error {
	if strings.TrimSpace(u.Prefix) == "" {
		return errors.New("prefix is required")
	}
	if strings.TrimSpace(u.BaseURL) == "" {
		return errors.New("baseUrl is required")
	}
	if strings.TrimSpace(u.APIKey) == "" {
		return errors.New("apiKey is required")
	}
	return nil
}
