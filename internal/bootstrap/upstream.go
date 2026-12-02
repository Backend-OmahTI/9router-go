package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"9router/proxy/internal/db"
)

// UpstreamSpec describes the OpenAI-compatible upstream this gateway proxies to
// (InferHub in the deployment this provisioner was written for). It is
// registered as a custom provider node so every model it serves is published
// under "<prefix>/<model>" and routed through the one upstream key.
type UpstreamSpec struct {
	Name    string // dashboard label, e.g. "InferHub"
	Prefix  string // model namespace, e.g. "inferhub" -> inferhub/claude-opus-5-5
	BaseURL string // e.g. https://api.inferhub.dev/v1
	APIKey  string // the upstream credential (kept here, never handed to members)
}

// nodeID returns the synthetic provider id a compatible node stores under. It
// matches the id the dashboard's create handler composes, so a node created
// here and one created in the UI are indistinguishable to every reader.
func (u UpstreamSpec) nodeID() string {
	return "openai-compatible-chat-" + u.Prefix
}

// ProvisionUpstream registers the upstream node and one connection to it, both
// idempotently: an existing node is left as-is, and an existing connection of
// the same name is left as-is. A redeploy therefore never duplicates rows or
// re-writes a working credential.
//
// Returns whether the node and the connection were created on this pass, so the
// caller can log the difference between "converged" and "already present".
func ProvisionUpstream(ctx context.Context, repo *db.Repo, u UpstreamSpec) (nodeCreated, connCreated bool, err error) {
	if repo == nil {
		return false, false, errors.New("bootstrap: nil repo")
	}
	u.Name = strings.TrimSpace(u.Name)
	u.Prefix = strings.TrimSpace(u.Prefix)
	u.BaseURL = strings.TrimSpace(u.BaseURL)
	u.APIKey = strings.TrimSpace(u.APIKey)
	if u.Prefix == "" {
		return false, false, errors.New("bootstrap: upstream prefix is required")
	}
	if u.BaseURL == "" {
		return false, false, errors.New("bootstrap: upstream baseUrl is required")
	}
	if u.APIKey == "" {
		return false, false, errors.New("bootstrap: upstream apiKey is required")
	}
	if u.Name == "" {
		u.Name = u.Prefix
	}

	id := u.nodeID()
	existing, _, err := repo.GetProviderNodeByID(id)
	if err != nil {
		return false, false, fmt.Errorf("bootstrap: read upstream node: %w", err)
	}
	if existing == nil {
		data, err := json.Marshal(map[string]any{
			"prefix":  u.Prefix,
			"apiType": "chat",
			"baseUrl": u.BaseURL,
		})
		if err != nil {
			return false, false, fmt.Errorf("bootstrap: encode upstream node: %w", err)
		}
		if _, err := repo.CreateProviderNode(id, "openai-compatible", u.Name, string(data)); err != nil {
			return false, false, fmt.Errorf("bootstrap: create upstream node: %w", err)
		}
		nodeCreated = true
	}

	// The connection carries the upstream key. Its provider column is the node
	// id, so model resolution and the compatible-node dispatch find it.
	conns, err := repo.GetProviderConnections(id, false)
	if err != nil {
		return nodeCreated, false, fmt.Errorf("bootstrap: list upstream connections: %w", err)
	}
	for _, c := range conns {
		if c != nil && c.Name != nil && strings.EqualFold(strings.TrimSpace(*c.Name), u.Name) {
			return nodeCreated, false, nil // already wired
		}
	}
	connData, err := json.Marshal(map[string]any{
		"apiKey":     u.APIKey,
		"testStatus": "active",
		"providerSpecificData": map[string]any{
			"prefix":   u.Prefix,
			"apiType":  "chat",
			"baseUrl":  u.BaseURL,
			"nodeName": u.Name,
		},
	})
	if err != nil {
		return nodeCreated, false, fmt.Errorf("bootstrap: encode upstream connection: %w", err)
	}
	if err := repo.CreateProviderConnectionFull(ctx, uuid.New().String(), id, "apikey", u.Name, nil, string(connData)); err != nil {
		return nodeCreated, false, fmt.Errorf("bootstrap: create upstream connection: %w", err)
	}
	return nodeCreated, true, nil
}
