package config

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nibzard/looper-go/internal/plugin"
	"github.com/BurntSushi/toml"
)

// Load loads configuration from multiple sources in priority order:
// 1. Defaults
// 2. User config file (~/.looper/looper.toml or OS-specific config dir)
// 3. Project config file (looper.toml or .looper.toml in current directory)
// 4. Environment variables
// 5. CLI flags
func Load(fs *flag.FlagSet, args []string) (*Config, error) {
	cfg := &Config{}

	// 1. Set defaults
	setDefaults(cfg)

	// 2. Try to load from user config file
	userConfigFile := findUserConfigFile()
	if userConfigFile != "" {
		if err := loadConfigFile(cfg, userConfigFile); err != nil {
			return nil, fmt.Errorf("loading user config file %s: %w", userConfigFile, err)
		}
	}

	// 3. Try to load from project config file (overrides user config)
	projectConfigFile := findProjectConfigFile()
	if projectConfigFile != "" {
		if err := loadConfigFile(cfg, projectConfigFile); err != nil {
			return nil, fmt.Errorf("loading project config file %s: %w", projectConfigFile, err)
		}
	}

	// 4. Override from environment
	loadFromEnv(cfg)

	// 5. Parse CLI flags (they override everything)
	if err := parseFlags(cfg, fs, args); err != nil {
		return nil, fmt.Errorf("parsing flags: %w", err)
	}

	// 6. Compute derived values
	if err := finalizeConfig(cfg); err != nil {
		return nil, fmt.Errorf("finalizing config: %w", err)
	}

	return cfg, nil
}

// LoadWithSources loads configuration and tracks the source of each value.
// Returns ConfigWithSources containing the config and a map of field names to their sources.
func LoadWithSources(fs *flag.FlagSet, args []string) (*ConfigWithSources, error) {
	sources := make(map[string]ConfigSource)
	cfg := &Config{}

	// 1. Set defaults (all fields start with default source)
	setDefaults(cfg)
	for _, field := range configFields() {
		sources[field] = SourceDefault
	}

	// 2. Try to load from user config file
	userConfigFile := findUserConfigFile()
	if userConfigFile != "" {
		if err := loadConfigFileWithSources(cfg, userConfigFile, sources, SourceUserFile); err != nil {
			return nil, fmt.Errorf("loading user config file %s: %w", userConfigFile, err)
		}
	}

	// 3. Try to load from project config file (overrides user config)
	projectConfigFile := findProjectConfigFile()
	if projectConfigFile != "" {
		if err := loadConfigFileWithSources(cfg, projectConfigFile, sources, SourceProjFile); err != nil {
			return nil, fmt.Errorf("loading project config file %s: %w", projectConfigFile, err)
		}
	}

	// 4. Override from environment
	loadFromEnvWithSources(cfg, sources)

	// 5. Parse CLI flags (they override everything)
	if err := parseFlagsWithSources(cfg, fs, args, sources); err != nil {
		return nil, fmt.Errorf("parsing flags: %w", err)
	}

	// 6. Compute derived values
	if err := finalizeConfig(cfg); err != nil {
		return nil, fmt.Errorf("finalizing config: %w", err)
	}

	return &ConfigWithSources{
		Config:  cfg,
		Sources: sources,
	}, nil
}

// configFields returns the list of configurable field names for source tracking.
func configFields() []string {
	return []string{
		"todo_file",
		"schema_file",
		"log_dir",
		"log_file",
		"max_iterations",
		"roles",
		"apply_summary",
		"git_init",
		"hook_command",
		"loop_delay_seconds",
		"codex_binary",
		"codex_model",
		"codex_reasoning",
		"codex_args",
		"claude_binary",
		"claude_model",
		"claude_args",
	}
}

// loadConfigFile loads TOML config from the given file.
func loadConfigFile(cfg *Config, path string) error {
	_, err := toml.DecodeFile(path, cfg)
	return err
}

// loadConfigFileWithSources loads TOML config and updates source tracking.
func loadConfigFileWithSources(cfg *Config, path string, sources map[string]ConfigSource, source ConfigSource) error {
	// Create a temporary config to see what values are in the file
	tempCfg := &Config{}
	if _, err := toml.DecodeFile(path, tempCfg); err != nil {
		return err
	}

	// Track non-default values
	if tempCfg.TodoFile != "" && tempCfg.TodoFile != DefaultTodoFile {
		setSource(cfg, &cfg.TodoFile, tempCfg.TodoFile, sources, "todo_file", source)
	}
	if tempCfg.SchemaFile != "" && tempCfg.SchemaFile != "to-do.schema.json" {
		setSource(cfg, &cfg.SchemaFile, tempCfg.SchemaFile, sources, "schema_file", source)
	}
	if tempCfg.LogDir != "" && tempCfg.LogDir != DefaultLogDir {
		setSource(cfg, &cfg.LogDir, tempCfg.LogDir, sources, "log_dir", source)
	}
	if tempCfg.LogFile != "" {
		setSource(cfg, &cfg.LogFile, tempCfg.LogFile, sources, "log_file", source)
	}
	if tempCfg.MaxIterations != 0 && tempCfg.MaxIterations != DefaultMaxIterations {
		setSource(cfg, &cfg.MaxIterations, tempCfg.MaxIterations, sources, "max_iterations", source)
	}
	if tempCfg.ApplySummary != DefaultApplySummary {
		setSource(cfg, &cfg.ApplySummary, tempCfg.ApplySummary, sources, "apply_summary", source)
	}
	if tempCfg.GitInit != true {
		setSource(cfg, &cfg.GitInit, tempCfg.GitInit, sources, "git_init", source)
	}
	if tempCfg.HookCommand != "" {
		setSource(cfg, &cfg.HookCommand, tempCfg.HookCommand, sources, "hook_command", source)
	}
	if tempCfg.LoopDelaySeconds != 0 {
		setSource(cfg, &cfg.LoopDelaySeconds, tempCfg.LoopDelaySeconds, sources, "loop_delay_seconds", source)
	}

	// Handle parallel config
	if tempCfg.Parallel.Enabled {
		setSource(cfg, &cfg.Parallel.Enabled, tempCfg.Parallel.Enabled, sources, "parallel_enabled", source)
	}
	if tempCfg.Parallel.MaxTasks != 0 {
		setSource(cfg, &cfg.Parallel.MaxTasks, tempCfg.Parallel.MaxTasks, sources, "parallel_max_tasks", source)
	}
	if tempCfg.Parallel.MaxAgentsPerTask != 0 {
		setSource(cfg, &cfg.Parallel.MaxAgentsPerTask, tempCfg.Parallel.MaxAgentsPerTask, sources, "parallel_max_agents_per_task", source)
	}
	if tempCfg.Parallel.Strategy != "" {
		setSource(cfg, &cfg.Parallel.Strategy, tempCfg.Parallel.Strategy, sources, "parallel_strategy", source)
	}
	if tempCfg.Parallel.FailFast {
		setSource(cfg, &cfg.Parallel.FailFast, tempCfg.Parallel.FailFast, sources, "parallel_fail_fast", source)
	}
	if tempCfg.Parallel.OutputMode != "" {
		setSource(cfg, &cfg.Parallel.OutputMode, tempCfg.Parallel.OutputMode, sources, "parallel_output_mode", source)
	}

	// Handle agent configs
	mergeAgentSources(cfg, tempCfg, sources, source, "codex", DefaultAgentBinaries()["codex"])
	mergeAgentSources(cfg, tempCfg, sources, source, "claude", DefaultAgentBinaries()["claude"])

	return nil
}

// finalizeConfig computes derived values and validates paths.
func finalizeConfig(cfg *Config) error {
	// Expand ~ in paths
	cfg.LogDir = expandPath(cfg.LogDir)
	cfg.LogFile = expandPath(cfg.LogFile)

	// Determine project root
	if cfg.ProjectRoot == "" {
		// Use current working directory
		wd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("getting working directory: %w", err)
		}
		cfg.ProjectRoot = wd
	}

	// Make paths absolute if they're relative
	if !filepath.IsAbs(cfg.TodoFile) {
		cfg.TodoFile = filepath.Join(cfg.ProjectRoot, cfg.TodoFile)
	}
	if !filepath.IsAbs(cfg.SchemaFile) {
		cfg.SchemaFile = filepath.Join(cfg.ProjectRoot, cfg.SchemaFile)
	}
	if cfg.LogFile != "" && !filepath.IsAbs(cfg.LogFile) {
		cfg.LogFile = filepath.Join(cfg.ProjectRoot, cfg.LogFile)
	}

	// Validate workflow configuration sections.
	for _, warning := range workflowConfigValidationWarnings(cfg) {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", warning)
	}

	// NOTE: Plugin registry initialization is deferred until needed
	// to avoid potential slowdowns or hangs during startup.
	// It will be initialized automatically when:
	// 1. A plugin command is run
	// 2. An agent/workflow from a plugin is requested
	// The registry can be manually initialized with: plugin.GetRegistry().Initialize(projectRoot)

	return nil
}

func workflowConfigValidationWarnings(cfg *Config) []string {
	workflowTypes := map[string]struct{}{
		"traditional":     {},
		"parallel":        {},
		"code-review":     {},
		"incident-triage": {},
	}

	workflowNames := make([]string, 0, len(workflowTypes))
	for name := range workflowTypes {
		workflowNames = append(workflowNames, name)
	}

	if plugin.GetRegistry().IsInitialized() {
		for _, p := range plugin.GetRegistry().ListWorkflows() {
			if p == nil {
				continue
			}
			workType := strings.TrimSpace(p.GetWorkflowType())
			if workType == "" {
				continue
			}
			if _, exists := workflowTypes[workType]; exists {
				continue
			}
			workflowTypes[workType] = struct{}{}
			workflowNames = append(workflowNames, workType)
		}
	}

	sort.Strings(workflowNames)

	unknown := make([]string, 0)
	for workflowName := range cfg.WorkflowConfigs {
		if _, ok := workflowTypes[workflowName]; ok {
			continue
		}
		unknown = append(unknown, workflowName)
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)

	warnings := make([]string, 0, len(unknown))
	for _, workflowName := range unknown {
		suggestions := workflowSuggestions(workflowName, workflowNames)
		if len(suggestions) == 0 {
			warnings = append(warnings, fmt.Sprintf(
				"workflow configuration section [workflows.%s] is not recognized. Supported sections: %s",
				workflowName,
				strings.Join(workflowNames, ", "),
			))
			continue
		}
		warnings = append(warnings, fmt.Sprintf(
			"workflow configuration section [workflows.%s] is not recognized. Did you mean [workflows.%s]? Supported sections: %s",
			workflowName,
			suggestions[0],
			strings.Join(workflowNames, ", "),
		))
	}
	return warnings
}

func workflowSuggestions(input string, candidates []string) []string {
	input = strings.TrimSpace(strings.ToLower(input))
	if input == "" {
		return nil
	}

	best := ""
	bestDistance := 3
	for _, candidate := range candidates {
		candidate = strings.ToLower(candidate)
		if candidate == input {
			continue
		}
		distance := levenshteinDistance(input, candidate)
		if distance < bestDistance {
			bestDistance = distance
			best = candidate
		}
	}

	if bestDistance <= 2 {
		return []string{best}
	}
	return nil
}

func levenshteinDistance(a, b string) int {
	if a == b {
		return 0
	}
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}

	matrix := make([][]int, len(a)+1)
	for i := range matrix {
		matrix[i] = make([]int, len(b)+1)
	}
	for i := 0; i <= len(a); i++ {
		matrix[i][0] = i
	}
	for j := 0; j <= len(b); j++ {
		matrix[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			matrix[i][j] = min(
				matrix[i-1][j]+1,
				matrix[i][j-1]+1,
				matrix[i-1][j-1]+cost,
			)
		}
	}
	return matrix[len(a)][len(b)]
}

func min(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}
