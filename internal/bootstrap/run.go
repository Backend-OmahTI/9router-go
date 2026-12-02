package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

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
)

// RunFromEnv provisions the upstream node and member keys declared in the
// environment. It is a no-op when neither variable is set, so an install that
// manages everything through the dashboard is unaffected.
//
// Fail-soft on purpose: a malformed blob is logged and skipped rather than
// crashing the boot. A gateway that starts without its seed keys is a
// recoverable annoyance; a gateway that refuses to start because of one typo in
// a teammate's budget is an outage.
func RunFromEnv(ctx context.Context, repo *db.Repo) {
	if repo == nil {
		return
	}
	if raw := strings.TrimSpace(os.Getenv(EnvUpstream)); raw != "" {
		var spec UpstreamSpec
		if err := json.Unmarshal([]byte(raw), &spec); err != nil {
			log.Error("bootstrap", "INFERHUB_UPSTREAM is not valid JSON; skipping", "error", err)
		} else if nc, cc, err := ProvisionUpstream(ctx, repo, spec); err != nil {
			log.Error("bootstrap", "provision upstream failed", "error", err)
		} else {
			log.Info("bootstrap", "upstream ready", "prefix", spec.Prefix, "nodeCreated", nc, "connectionCreated", cc)
		}
	}
	if raw := strings.TrimSpace(os.Getenv(EnvMembers)); raw != "" {
		specs, err := parseMembers(raw)
		if err != nil {
			log.Error("bootstrap", "MEMBER_KEYS is not valid JSON; skipping", "error", err)
			return
		}
		results, err := ProvisionMembers(ctx, repo, specs)
		if err != nil {
			log.Error("bootstrap", "provision members failed", "error", err)
			return
		}
		for _, r := range results {
			switch {
			case r.Created:
				// The generated secret is shown exactly once, here, in the
				// boot log. An operator who needs to hand it to a teammate
				// either reads it now or sets an explicit `key` in the spec.
				log.Info("bootstrap", "member key created", "name", r.Name, "id", r.KeyID, "secret", r.Secret)
			case r.Skipped:
				log.Info("bootstrap", "member key skipped", "name", r.Name, "reason", r.Reason)
			}
		}
	}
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
