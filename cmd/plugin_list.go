// Package cmd implements the CLI command structure for looper.
package cmd

import (
	"context"
	"fmt"
	"os"
	"sort"

	"github.com/nibzard/looper-go/internal/config"
	"github.com/nibzard/looper-go/internal/plugin"
)

// PluginListCommand handles listing installed plugins.
type PluginListCommand struct {
	config     *config.Config
	showAll    bool
	category   string
	verbose    bool
}

// NewPluginListCommand creates a new plugin list command.
func NewPluginListCommand(cfg *config.Config) *PluginListCommand {
	return &PluginListCommand{
		config: cfg,
	}
}

// Run executes the plugin list command.
func (c *PluginListCommand) Run(ctx context.Context, args []string) error {
	// Parse options
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--all":
			c.showAll = true
		case "--verbose", "-v":
			c.verbose = true
		case "--category":
			if i+1 < len(args) {
				i++
				c.category = args[i]
			}
		case "--help", "-h":
			return c.printUsage()
		}
	}

	// Initialize registry
	registry, err := initializePluginRegistry(c.config)
	if err != nil {
		return pluginCommandErrorf("list", "initializing plugin registry: %w", err)
	}

	// Get all plugins
	plugins := registry.List()
	discoveryFailures := []plugin.PluginDiscoveryFailure{}
	if loader := registry.GetLoader(); loader != nil {
		discoveryFailures = loader.DiscoveryFailures()
	}

	if !c.showAll {
		filtered := make([]*plugin.Plugin, 0, len(plugins))
		for _, p := range plugins {
			if p.Scope != plugin.ScopeBuiltin {
				filtered = append(filtered, p)
			}
		}
		plugins = filtered
	}

	// Filter by category if specified
	if c.category != "" {
		category := plugin.PluginCategory(c.category)
		var filtered []*plugin.Plugin
		for _, p := range plugins {
			if p.Category == category {
				filtered = append(filtered, p)
			}
		}
		plugins = filtered
	}

	// Sort plugins by name
	sort.Slice(plugins, func(i, j int) bool {
		return plugins[i].Name < plugins[j].Name
	})

	// Print plugins
	if len(plugins) == 0 {
		if c.showAll {
			fmt.Println("No plugins installed")
		} else {
			fmt.Println("No plugins installed (use --all to include built-in plugins)")
		}
		c.printDiscoveryHealth(discoveryFailures)
		return nil
	}

	fmt.Printf("Found %d plugin(s):\n\n", len(plugins))

	for _, p := range plugins {
		c.printPlugin(p)
	}

	// Print discovery health summary when verbose output is requested.
	if c.verbose {
		c.printDiscoveryHealth(discoveryFailures)
	}

	return nil
}

// printPlugin prints information about a single plugin.
func (c *PluginListCommand) printPlugin(p *plugin.Plugin) {
	// Format: name@version (scope) - category
	scope := p.Scope.String()
	version := p.Version
	if version == "" {
		version = "unknown"
	}

	fmt.Printf("  %s@%s (%s) - %s", p.Name, version, scope, p.Category)

	if c.verbose {
		// Add more details
		fmt.Printf("\n")

		// Description
		if p.Manifest != nil && p.Manifest.Description != "" {
			fmt.Printf("    Description: %s\n", p.Manifest.Description)
		}

		// Author
		if p.Manifest != nil && p.Manifest.Plugin.Author != "" {
			fmt.Printf("    Author: %s\n", p.Manifest.Plugin.Author)
		}

		// Type-specific info
		if p.IsAgent() {
			fmt.Printf("    Agent Type: %s\n", p.GetAgentType())
		} else if p.IsWorkflow() {
			fmt.Printf("    Workflow Type: %s\n", p.GetWorkflowType())
		}

		// Path
		fmt.Printf("    Path: %s\n", p.Path)

		// Binary
		fmt.Printf("    Binary: %s\n", p.BinaryPath)
	} else {
		fmt.Printf("\n")
	}
}

// printDiscoveryHealth prints plugin discovery failures when verbose output is requested.
func (c *PluginListCommand) printDiscoveryHealth(failures []plugin.PluginDiscoveryFailure) {
	if len(failures) == 0 {
		return
	}

	fmt.Println("\nDiscovery health report:")

	for _, failure := range failures {
		fmt.Printf("  - %s (%s)\n", failure.Name, failure.Scope)
		fmt.Printf("      scope: %s\n", failure.Scope)
		fmt.Printf("      path: %s\n", failure.Path)
		fmt.Printf("      reason: %s\n", failure.Error)
	}
}

// printUsage prints usage information.
func (c *PluginListCommand) printUsage() error {
	fmt.Fprintf(os.Stderr, `Usage: looper plugin list [options]

List installed non-built-in plugins.

Options:
  --all                 Show all plugins including built-ins
  --category <cat>      Filter by category (agent, workflow)
  --verbose, -v         Show detailed information
  --help, -h            Show this help message

Examples:
  looper plugin list
  looper plugin list --all
  looper plugin list --verbose
  looper plugin list --category agent
`)
	return nil
}
