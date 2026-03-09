// Package agents defines Codex and Claude runners.
package agents

import "github.com/nibzard/looper-go/internal/plugin"

// Registry holds registered agent types and their factories.
var Registry = map[AgentType]AgentFactory{}

// RegisterAgent registers an agent type with its factory.
// This allows external code to register new agent types (e.g., opencode, ampcode).
func RegisterAgent(agentType AgentType, factory AgentFactory) {
	Registry[agentType] = factory
}

// init registers the built-in agent types.
func init() {
	RegisterAgent(AgentTypeCodex, func(cfg Config) (Agent, error) {
		return NewCodexAgent(cfg), nil
	})
	RegisterAgent(AgentTypeClaude, func(cfg Config) (Agent, error) {
		return NewClaudeAgent(cfg), nil
	})
}

// IsAgentTypeRegistered returns true if the agent type is registered.
func IsAgentTypeRegistered(agentType string) bool {
	_, ok := Registry[AgentType(agentType)]
	if ok {
		return true
	}
	registry := plugin.GetRegistry()
	if registry.IsInitialized() {
		if p := registry.GetByAgentType(agentType); p != nil {
			return true
		}
	}
	return false
}

// RegisteredAgentTypes returns a list of all registered agent types.
func RegisteredAgentTypes() []string {
	seen := make(map[string]struct{})
	types := make([]string, 0, len(Registry))
	for t := range Registry {
		name := string(t)
		seen[name] = struct{}{}
		types = append(types, name)
	}
	registry := plugin.GetRegistry()
	if registry.IsInitialized() {
		for _, t := range registry.AgentTypes() {
			if _, ok := seen[t]; ok {
				continue
			}
			seen[t] = struct{}{}
			types = append(types, t)
		}
	}
	return types
}
