package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nibzard/looper-go/internal/agents"
	"github.com/nibzard/looper-go/internal/config"
	"github.com/nibzard/looper-go/internal/hooks"
	"github.com/nibzard/looper-go/internal/logging"
	"github.com/nibzard/looper-go/internal/prompts"
	"github.com/nibzard/looper-go/internal/todo"
)

// Loop manages the iteration flow and state transitions.
type Loop struct {
	cfg               *config.Config
	promptStore       *prompts.Store
	renderer          *prompts.Renderer
	todoFile          *todo.File
	todoPath          string
	schemaPath        string
	summarySchemaPath string
	runLogger         *logging.RunLogger
	logWriter         agents.LogWriter
	consoleLogWriter  agents.LogWriter
	consoleLogFile    *os.File
	todoMu            sync.Mutex
	workDir           string
}

// New creates a new loop instance.
func New(cfg *config.Config, workDir string) (*Loop, error) {
	// Run git init if enabled before bootstrap
	if cfg.GitInit {
		if err := ensureGitRepo(workDir); err != nil {
			// Non-fatal: log and continue
			fmt.Fprintf(os.Stderr, "Note: %v\n", err)
		}
	}

	// Create prompt store
	promptDir := cfg.PromptDir
	if !config.PromptDevModeEnabled() {
		promptDir = ""
	}
	promptStore := prompts.NewStore(workDir, promptDir)

	// Resolve todo file path
	todoPath := cfg.TodoFile
	if !filepath.IsAbs(todoPath) {
		todoPath = filepath.Join(workDir, todoPath)
	}

	// Resolve schema path
	schemaPath := cfg.SchemaFile
	if !filepath.IsAbs(schemaPath) {
		schemaPath = filepath.Join(workDir, schemaPath)
	}

	// Resolve summary schema path (from prompt store)
	summarySchemaPath := filepath.Join(promptStore.Dir(), prompts.SummarySchema)

	// Load or bootstrap todo file and validate/repair if needed.
	todoFile, err := loadAndValidateTodo(workDir, todoPath, schemaPath, promptStore, cfg)
	if err != nil {
		return nil, fmt.Errorf("load todo file: %w", err)
	}

	// Initialize run logger
	runLogger, err := logging.NewRunLogger(cfg.LogDir, workDir)
	if err != nil {
		return nil, fmt.Errorf("init run logger: %w", err)
	}
	logWriter := agents.NewIOStreamLogWriter(runLogger.Writer())

	var consoleLogWriter agents.LogWriter
	var consoleLogFile *os.File
	if cfg.LogFile != "" {
		logDir := filepath.Dir(cfg.LogFile)
		if logDir != "" && logDir != "." {
			if err := os.MkdirAll(logDir, 0755); err != nil {
				return nil, fmt.Errorf("create log file directory: %w", err)
			}
		}
		f, err := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
		if err != nil {
			return nil, fmt.Errorf("open log file: %w", err)
		}
		consoleLogFile = f
		consoleOpts := agents.ConsoleLogOptions{
			Level:           agents.ParseLogLevel(cfg.LogLevel),
			Formatter:       agents.ParseLogFormatter(cfg.LogFormat),
			ReportTimestamp: cfg.LogTimestamps,
			ReportCaller:    cfg.LogCaller,
			Prefix:          "looper",
		}
		consoleLogWriter = agents.NewConsoleLogWriterWithOutput(consoleOpts, f)
	}

	return &Loop{
		cfg:               cfg,
		promptStore:       promptStore,
		renderer:          prompts.NewRenderer(promptStore),
		todoFile:          todoFile,
		todoPath:          todoPath,
		schemaPath:        schemaPath,
		summarySchemaPath: summarySchemaPath,
		runLogger:         runLogger,
		logWriter:         logWriter,
		consoleLogWriter:  consoleLogWriter,
		consoleLogFile:    consoleLogFile,
		workDir:           workDir,
	}, nil
}

// ensureSchemaExists ensures the schema file exists, creating it if necessary.
// The schema is read from the bundled prompt assets and written to the project root.
func ensureSchemaExists(schemaPath string) error {
	// Check if schema already exists
	if info, err := os.Stat(schemaPath); err == nil {
		if info.IsDir() {
			return fmt.Errorf("schema path is a directory: %s", schemaPath)
		}
		if err := ensureSchemaHasSourceFiles(schemaPath); err != nil {
			return fmt.Errorf("ensure schema fields: %w", err)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat schema file: %w", err)
	}

	// Ensure directory exists
	schemaDir := filepath.Dir(schemaPath)
	if schemaDir != "" && schemaDir != "." {
		if err := os.MkdirAll(schemaDir, 0755); err != nil {
			return fmt.Errorf("create schema directory: %w", err)
		}
	}

	// Read the bundled schema from prompts
	// The schema is embedded in the binary at build time
	bundledSchema, err := prompts.BundledSchema()
	if err != nil {
		return fmt.Errorf("get bundled schema: %w", err)
	}

	// Write the schema to the project root
	if err := os.WriteFile(schemaPath, bundledSchema, 0644); err != nil {
		return fmt.Errorf("write schema file: %w", err)
	}

	return nil
}

func ensureSchemaHasSourceFiles(schemaPath string) error {
	data, err := os.ReadFile(schemaPath)
	if err != nil {
		return fmt.Errorf("read schema file: %w", err)
	}

	var schema map[string]interface{}
	if err := json.Unmarshal(data, &schema); err != nil {
		return nil
	}

	changed := false

	properties, ok := schema["properties"].(map[string]interface{})
	if !ok {
		properties = map[string]interface{}{}
		schema["properties"] = properties
		changed = true
	}
	if _, ok := properties["source_files"]; !ok {
		properties["source_files"] = map[string]interface{}{
			"type": "array",
			"items": map[string]interface{}{
				"type": "string",
			},
		}
		changed = true
	}

	requiredSet := map[string]bool{}
	requiredList := []string{}
	switch raw := schema["required"].(type) {
	case []interface{}:
		for _, item := range raw {
			s, ok := item.(string)
			if !ok || requiredSet[s] {
				continue
			}
			requiredSet[s] = true
			requiredList = append(requiredList, s)
		}
	case []string:
		for _, s := range raw {
			if requiredSet[s] {
				continue
			}
			requiredSet[s] = true
			requiredList = append(requiredList, s)
		}
	}

	if !requiredSet["source_files"] {
		requiredList = append(requiredList, "source_files")
		schema["required"] = requiredList
		changed = true
	}

	if !changed {
		return nil
	}

	output, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal schema file: %w", err)
	}
	output = append(output, '\n')
	if err := os.WriteFile(schemaPath, output, 0644); err != nil {
		return fmt.Errorf("write schema file: %w", err)
	}

	return nil
}

// ensureGitRepo initializes a git repository if one doesn't exist.
// It checks for git availability and returns an error (non-fatal) if git is not available
// or if initialization fails.
func ensureGitRepo(workDir string) error {
	// Check if git is available
	gitPath, err := exec.LookPath("git")
	if err != nil {
		return fmt.Errorf("git not found in PATH, skipping git init")
	}

	// Check if .git directory already exists
	gitDir := filepath.Join(workDir, ".git")
	if info, err := os.Stat(gitDir); err == nil {
		if info.IsDir() {
			// Already a git repo
			return nil
		}
		return fmt.Errorf(".git exists but is not a directory")
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat .git: %w", err)
	}

	// Run git init
	cmd := exec.Command(gitPath, "init")
	cmd.Dir = workDir
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git init failed: %w", err)
	}

	fmt.Fprintf(os.Stderr, "Initialized git repository in %s\n", workDir)
	return nil
}

func loadAndValidateTodo(workDir, todoPath, schemaPath string, promptStore *prompts.Store, cfg *config.Config) (*todo.File, error) {
	// Ensure schema file exists
	if err := ensureSchemaExists(schemaPath); err != nil {
		return nil, fmt.Errorf("ensure schema exists: %w", err)
	}

	// Load or bootstrap todo file
	todoFile, err := loadOrBootstrapTodo(workDir, todoPath, schemaPath, promptStore, cfg)
	if err != nil {
		return nil, err
	}

	// Validate todo file
	result := todoFile.Validate(todo.ValidationOptions{
		SchemaPath: schemaPath,
	})
	if !result.Valid {
		// Try to repair the file
		todoFile, err = repairTodoFile(workDir, todoPath, schemaPath, promptStore, cfg, result)
		if err != nil {
			return nil, fmt.Errorf("todo file validation failed and repair failed: %w (validation errors: %v)", err, result.Errors)
		}
	}

	// Validate dependencies
	if err := todoFile.ValidateDependencies(); err != nil {
		return nil, fmt.Errorf("todo file dependency validation failed: %w", err)
	}

	return todoFile, nil
}

// loadOrBootstrapTodo loads the todo file, or bootstraps it if missing.
func loadOrBootstrapTodo(workDir, todoPath, schemaPath string, promptStore *prompts.Store, cfg *config.Config) (*todo.File, error) {
	// Try to load existing file
	todoFile, err := todo.Load(todoPath)
	if err == nil {
		return todoFile, nil
	}

	// File doesn't exist - bootstrap it
	if os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "Todo file not found at %s, bootstrapping...\n", todoPath)
		if err := bootstrapTodo(workDir, todoPath, schemaPath, promptStore, cfg); err != nil {
			return nil, fmt.Errorf("bootstrap todo file: %w", err)
		}
		// Load the newly created file
		return todo.Load(todoPath)
	}

	// Attempt repair for load errors (e.g., invalid JSON)
	fmt.Fprintf(os.Stderr, "Todo file failed to load, attempting repair...\n")
	validationResult := &todo.ValidationResult{
		Valid:  false,
		Errors: []error{err},
	}
	todoFile, repairErr := repairTodoFile(workDir, todoPath, schemaPath, promptStore, cfg, validationResult)
	if repairErr != nil {
		return nil, fmt.Errorf("load todo file: %w; repair failed: %v", err, repairErr)
	}

	return todoFile, nil
}

// bootstrapTodo creates a new todo file by running the bootstrap agent.
func bootstrapTodo(workDir, todoPath, schemaPath string, promptStore *prompts.Store, cfg *config.Config) error {
	ctx := context.Background()

	renderer := prompts.NewRenderer(promptStore)
	promptData := prompts.NewDataForBootstrap(
		todoPath,
		schemaPath,
		workDir,
		cfg.UserPrompt,
		time.Now(),
	)
	prompt, err := renderer.Render(prompts.BootstrapPrompt, promptData)
	if err != nil {
		return fmt.Errorf("render bootstrap prompt: %w", err)
	}

	bootstrapAgentType := cfg.GetBootstrapAgent()
	logWriter := agents.NewIOStreamLogWriter(os.Stderr)

	_, err = runAgentWithConfig(ctx, cfg, bootstrapAgentType, prompt, "", workDir, logWriter)
	if err != nil && !errors.Is(err, agents.ErrSummaryMissing) {
		return fmt.Errorf("run bootstrap agent: %w", err)
	}

	if err := verifyTodoFileCreated(todoPath); err != nil {
		return err
	}

	return nil
}

// repairTodoFile repairs an invalid todo file by running the repair agent.
func repairTodoFile(workDir, todoPath, schemaPath string, promptStore *prompts.Store, cfg *config.Config, validationResult *todo.ValidationResult) (*todo.File, error) {
	ctx := context.Background()

	fmt.Fprintf(os.Stderr, "Todo file validation failed, attempting repair...\n")
	for _, e := range validationResult.Errors {
		fmt.Fprintf(os.Stderr, "  - %v\n", e)
	}

	errMsg := validationErrorsMessage(validationResult.Errors)

	renderer := prompts.NewRenderer(promptStore)
	promptData := prompts.NewDataForRepair(
		todoPath,
		schemaPath,
		workDir,
		errMsg,
		time.Now(),
	)
	prompt, err := renderer.Render(prompts.RepairPrompt, promptData)
	if err != nil {
		return nil, fmt.Errorf("render repair prompt: %w", err)
	}

	repairAgentType := cfg.GetRepairAgent()
	logWriter := agents.NewIOStreamLogWriter(os.Stderr)

	_, err = runAgentWithConfig(ctx, cfg, repairAgentType, prompt, "", workDir, logWriter)
	if err != nil && !errors.Is(err, agents.ErrSummaryMissing) {
		return nil, fmt.Errorf("run repair agent: %w", err)
	}

	// Reload the repaired file
	todoFile, err := todo.Load(todoPath)
	if err != nil {
		return nil, fmt.Errorf("load repaired todo file: %w", err)
	}

	// Validate the repaired file
	result := todoFile.Validate(todo.ValidationOptions{
		SchemaPath: schemaPath,
	})
	if !result.Valid {
		return nil, fmt.Errorf("repaired file still invalid: %w", result.Errors[0])
	}

	fmt.Fprintf(os.Stderr, "Todo file repaired successfully.\n")
	return todoFile, nil
}

// Run executes the main loop.
func (l *Loop) Run(ctx context.Context) error {
	if l.runLogger != nil {
		defer l.runLogger.Close()
	}
	if l.consoleLogFile != nil {
		defer l.consoleLogFile.Close()
	}

	// Dispatch to parallel or sequential execution
	if l.cfg.Parallel.Enabled {
		return l.RunParallel(ctx)
	}

	return l.RunSequential(ctx)
}

// RunSequential executes the loop sequentially (one task at a time).
func (l *Loop) RunSequential(ctx context.Context) error {
	for i := 1; i <= l.cfg.MaxIterations; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		task := l.todoFile.SelectTask()
		if task == nil {
			done, err := l.runReviewAndMaybeFinish(ctx, i)
			if err != nil {
				return err
			}
			if done {
				break
			}
			continue
		}

		if err := l.runIteration(ctx, i, task); err != nil {
			return fmt.Errorf("iteration %d: %w", i, err)
		}

		if err := l.delayBetweenIterations(ctx); err != nil {
			return err
		}
	}

	return nil
}

func (l *Loop) runReviewAndMaybeFinish(ctx context.Context, iter int) (bool, error) {
	if err := l.runReview(ctx, iter); err != nil {
		return false, fmt.Errorf("review pass: %w", err)
	}
	if l.todoFile.SelectTask() != nil {
		return false, nil
	}
	l.addProjectDoneMarker()
	return true, nil
}

func (l *Loop) delayBetweenIterations(ctx context.Context) error {
	if l.cfg.LoopDelaySeconds <= 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Duration(l.cfg.LoopDelaySeconds) * time.Second):
		return nil
	}
}

// runIteration executes a single iteration for a task.
func (l *Loop) runIteration(ctx context.Context, iter int, task *todo.Task) error {
	agentType := l.cfg.IterSchedule(iter)
	return l.runAgentForTask(ctx, iter, task, agentType, iterationLabel(iter))
}

// runAgentForTask runs an agent for a specific task and handles the complete flow.
func (l *Loop) runAgentForTask(ctx context.Context, iter int, task *todo.Task, agentType, label string) error {
	if err := l.markTaskDoing(task.ID); err != nil {
		return err
	}

	logWriter := l.multiLogWriter()
	prompt := l.renderIterationPrompt(iter, task, agentType)
	l.printPromptIfDevMode(iter, "Iteration", prompt)

	summary, err := l.runAgentStep(ctx, agentType, prompt, label, logWriter)
	if err != nil {
		_ = l.markTaskBlocked(task.ID)
		return err
	}

	return l.finalizeStep(summary, task.ID, logWriter)
}

// runReview executes the review pass.
func (l *Loop) runReview(ctx context.Context, iter int) error {
	agentType := l.cfg.GetReviewAgent()
	label := reviewLabel(iter)
	logWriter := l.multiLogWriter()
	prompt := l.renderReviewPrompt(iter)
	l.printPromptIfDevMode(iter, "Review", prompt)

	summary, err := l.runAgentStep(ctx, agentType, prompt, label, logWriter)
	if err != nil {
		return fmt.Errorf("run review agent: %w", err)
	}

	return l.finalizeStep(summary, "", logWriter)
}

// applySummary applies a summary to the todo file.
func (l *Loop) applySummary(summary *agents.Summary) error {
	if summary.TaskID == "" {
		return nil
	}

	// Validate summary against schema before applying
	if err := agents.ValidateSummary(summary, l.summarySchemaPath); err != nil {
		return fmt.Errorf("summary validation failed: %w", err)
	}

	if summary.Status == "skipped" {
		return nil
	}

	l.todoMu.Lock()
	defer l.todoMu.Unlock()

	// Map status
	var status todo.Status
	switch summary.Status {
	case "done":
		status = todo.StatusDone
	case "blocked":
		status = todo.StatusBlocked
	case "doing":
		status = todo.StatusDoing
	default:
		status = todo.StatusTodo
	}

	// Update existing task or add new one
	task := l.todoFile.GetTask(summary.TaskID)
	if task != nil {
		// Update existing task
		if err := l.todoFile.SetTaskStatus(summary.TaskID, status); err != nil {
			return fmt.Errorf("set task status: %w", err)
		}
		if summary.Summary != "" || len(summary.Files) > 0 || len(summary.Blockers) > 0 {
			if err := l.todoFile.UpdateTask(summary.TaskID, func(t *todo.Task) {
				if summary.Summary != "" {
					t.Details = summary.Summary
				}
				if len(summary.Files) > 0 {
					t.Files = mergeStrings(t.Files, summary.Files)
				}
				if len(summary.Blockers) > 0 {
					t.Blockers = mergeStrings(t.Blockers, summary.Blockers)
				}
			}); err != nil {
				return fmt.Errorf("update task: %w", err)
			}
		}
	} else {
		// Add new task
		l.todoFile.AddTask(todo.Task{
			ID:       summary.TaskID,
			Title:    summary.Summary,
			Priority: 2,
			Status:   status,
			Details:  summary.Summary,
			Files:    summary.Files,
			Blockers: summary.Blockers,
		})
	}

	return l.saveTodoLocked()
}

// addProjectDoneMarker adds a project-done task to indicate completion.
func (l *Loop) addProjectDoneMarker() {
	l.todoMu.Lock()
	defer l.todoMu.Unlock()
	if l.hasProjectDoneMarkerLocked() {
		return
	}
	l.todoFile.AddTask(todo.Task{
		ID:       "PROJECT-DONE",
		Title:    "Project done: no new tasks",
		Priority: 5,
		Status:   todo.StatusDone,
		Details:  "Review found no new tasks.",
		Tags:     []string{"project-done"},
	})
	_ = l.saveTodoLocked()
}

// hasProjectDoneMarker returns true if a project-done task already exists.
func (l *Loop) hasProjectDoneMarker() bool {
	l.todoMu.Lock()
	defer l.todoMu.Unlock()
	return l.hasProjectDoneMarkerLocked()
}

func (l *Loop) hasProjectDoneMarkerLocked() bool {
	for i := range l.todoFile.Tasks {
		task := l.todoFile.Tasks[i]
		if strings.EqualFold(task.ID, "project-done") {
			return true
		}
		for _, tag := range task.Tags {
			if strings.EqualFold(tag, "project-done") {
				return true
			}
		}
	}
	return false
}

// saveTodo saves the todo file.
func (l *Loop) saveTodo() error {
	l.todoMu.Lock()
	defer l.todoMu.Unlock()
	return l.saveTodoLocked()
}

func (l *Loop) saveTodoLocked() error {
	return l.todoFile.Save(l.todoPath)
}

// reloadTodo reloads the todo file and applies validation/repair.
func (l *Loop) reloadTodo() error {
	l.todoMu.Lock()
	defer l.todoMu.Unlock()
	todoFile, err := loadAndValidateTodo(l.workDir, l.todoPath, l.schemaPath, l.promptStore, l.cfg)
	if err != nil {
		return err
	}
	l.todoFile = todoFile
	return nil
}

func (l *Loop) runHook(ctx context.Context, label string, logWriter agents.LogWriter) {
	if l.cfg.HookCommand == "" {
		return
	}
	if logWriter == nil {
		logWriter = agents.NullLogWriter{}
	}
	result, err := hooks.Invoke(ctx, hooks.Options{
		Command:         l.cfg.HookCommand,
		LastMessagePath: l.lastMessagePath(label),
		Label:           label,
		WorkDir:         l.workDir,
	})
	if result.Ran {
		_ = logWriter.Write(agents.LogEvent{
			Type:      "command",
			Timestamp: time.Now().UTC(),
			Command:   result.Command,
			ExitCode:  result.ExitCode,
		})
	}
	if err != nil {
		_ = logWriter.Write(agents.LogEvent{
			Type:      "error",
			Timestamp: time.Now().UTC(),
			Content:   fmt.Sprintf("hook: %v", err),
		})
	}
}

// mergeStrings merges two string slices, preserving order and uniqueness.
// Elements from existing are kept, then any new elements from added are appended.
func mergeStrings(existing, added []string) []string {
	seen := make(map[string]bool)
	var result []string

	// Add existing elements
	for _, s := range existing {
		if !seen[s] {
			seen[s] = true
			result = append(result, s)
		}
	}

	// Add new elements
	for _, s := range added {
		if !seen[s] {
			seen[s] = true
			result = append(result, s)
		}
	}

	return result
}

// runAgentWithConfig runs an agent with the given configuration.
// This is a standalone helper used by bootstrap and repair flows.
func runAgentWithConfig(ctx context.Context, cfg *config.Config, agentType, prompt, label, workDir string, logWriter agents.LogWriter) (*agents.Summary, error) {
	agentCfg := buildAgentConfigFromConfig(cfg, agentType, workDir)
	agent, err := agents.NewAgent(agents.AgentType(agentType), agentCfg)
	if err != nil {
		return nil, fmt.Errorf("create agent: %w", err)
	}
	return agent.Run(ctx, prompt, logWriter)
}

// verifyTodoFileCreated checks that the todo file was created and is valid.
func verifyTodoFileCreated(todoPath string) error {
	// Validate path is not empty
	if todoPath == "" {
		return fmt.Errorf("todo path is empty")
	}

	// Clean the path to handle any edge cases
	todoPath = filepath.Clean(todoPath)

	info, err := os.Stat(todoPath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("todo file was not created at %s", todoPath)
		}
		// Check for invalid path errors
		if os.IsPermission(err) {
			return fmt.Errorf("permission denied accessing todo file at %s", todoPath)
		}
		return fmt.Errorf("stat todo file: %w", err)
	}
	if info == nil {
		return fmt.Errorf("todo file info is nil for path %s", todoPath)
	}
	if info.IsDir() {
		return fmt.Errorf("todo path is a directory: %s", todoPath)
	}
	// Check if file is empty (likely an error condition)
	if info.Size() == 0 {
		return fmt.Errorf("todo file is empty at %s", todoPath)
	}
	return nil
}

// validationErrorsMessage formats validation errors into a single string.
func validationErrorsMessage(errors []error) string {
	if len(errors) == 0 {
		return ""
	}
	errParts := make([]string, 0, len(errors))
	for _, e := range errors {
		errParts = append(errParts, e.Error())
	}
	return strings.Join(errParts, "\n")
}

func iterationLabel(iter int) string {
	return fmt.Sprintf("iter-%d", iter)
}

func reviewLabel(iter int) string {
	return fmt.Sprintf("review-%d", iter)
}

// multiLogWriter returns a log writer that writes to both the log file and console.
func (l *Loop) multiLogWriter() agents.LogWriter {
	w := l.logWriter
	if w == nil {
		w = agents.NullLogWriter{}
	}
	if os.Getenv("LOOPER_QUIET") != "" {
		return w
	}
	if l.consoleLogWriter != nil {
		return agents.NewMultiLogWriter(w, l.consoleLogWriter)
	}

	// Create console logger with config options
	consoleOpts := agents.ConsoleLogOptions{
		Level:           agents.ParseLogLevel(l.cfg.LogLevel),
		Formatter:       agents.ParseLogFormatter(l.cfg.LogFormat),
		ReportTimestamp: l.cfg.LogTimestamps,
		ReportCaller:    l.cfg.LogCaller,
		Prefix:          "looper",
	}
	consoleWriter := agents.NewConsoleLogWriter(consoleOpts)

	return agents.NewMultiLogWriter(w, consoleWriter)
}

// renderIterationPrompt renders the iteration prompt for a task.
func (l *Loop) renderIterationPrompt(iter int, task *todo.Task, agentType string) string {
	promptData := prompts.NewData(
		l.todoPath,
		l.schemaPath,
		l.workDir,
		prompts.Task{
			ID:     task.ID,
			Title:  task.Title,
			Status: string(task.Status),
		},
		iter,
		agentType,
		time.Now(),
	)
	prompt, err := l.renderer.Render(prompts.IterationPrompt, promptData)
	if err != nil {
		return fmt.Sprintf("// Error rendering prompt: %v", err)
	}
	return prompt
}

// renderReviewPrompt renders the review prompt.
func (l *Loop) renderReviewPrompt(iter int) string {
	promptData := prompts.NewData(
		l.todoPath,
		l.schemaPath,
		l.workDir,
		prompts.Task{},
		iter,
		"review",
		time.Now(),
	)
	prompt, err := l.renderer.Render(prompts.ReviewPrompt, promptData)
	if err != nil {
		return fmt.Sprintf("// Error rendering prompt: %v", err)
	}
	return prompt
}

// printPromptIfDevMode prints the prompt if dev mode is enabled.
func (l *Loop) printPromptIfDevMode(iter int, label string, prompt string) {
	if l.cfg.PrintPrompt && config.PromptDevModeEnabled() {
		fmt.Fprintf(os.Stdout, "\n=== %s %d Prompt ===\n%s\n=== End Prompt ===\n\n", label, iter, prompt)
	}
}

// runAgent runs an agent with the given parameters.
func (l *Loop) runAgent(ctx context.Context, agentType, prompt, label string, logWriter agents.LogWriter) (*agents.Summary, error) {
	agentCfg := buildAgentConfigFromConfig(l.cfg, agentType, l.workDir)
	agentCfg.LastMessagePath = l.lastMessagePath(label)
	agent, err := agents.NewAgent(agents.AgentType(agentType), agentCfg)
	if err != nil {
		return nil, fmt.Errorf("create agent: %w", err)
	}
	return agent.Run(ctx, prompt, logWriter)
}

// runAgentStep runs an agent with hook execution and returns the summary.
func (l *Loop) runAgentStep(ctx context.Context, agentType, prompt, label string, logWriter agents.LogWriter) (*agents.Summary, error) {
	summary, err := l.runAgent(ctx, agentType, prompt, label, logWriter)
	l.runHook(ctx, label, logWriter)
	if err != nil {
		return nil, fmt.Errorf("run agent: %w", err)
	}
	return summary, nil
}

// finalizeStep reloads the todo file and applies the summary if configured.
func (l *Loop) finalizeStep(summary *agents.Summary, expectedTaskID string, logWriter agents.LogWriter) error {
	if err := l.reloadAndLog(logWriter); err != nil {
		return err
	}

	// For tasks with expected ID, validate task_id match before applying
	if expectedTaskID != "" {
		return l.validateAndApplySummary(summary, expectedTaskID, logWriter)
	}

	// For review pass, apply summary directly if configured
	return l.maybeApplySummary(summary, logWriter)
}

// reloadAndLog reloads the todo file and logs any error.
func (l *Loop) reloadAndLog(logWriter agents.LogWriter) error {
	if err := l.reloadTodo(); err != nil {
		_ = logWriter.Write(agents.LogEvent{
			Type:      "error",
			Timestamp: time.Now().UTC(),
			Content:   fmt.Sprintf("reload todo file: %v", err),
		})
		return fmt.Errorf("reload todo file: %w", err)
	}
	return nil
}

// validateAndApplySummary validates the summary matches the expected task and applies it.
func (l *Loop) validateAndApplySummary(summary *agents.Summary, expectedTaskID string, logWriter agents.LogWriter) error {
	// If summary has a task_id, ensure it matches the expected task
	if summary.TaskID != "" && summary.TaskID != expectedTaskID {
		_ = logWriter.Write(agents.LogEvent{
			Type:      "error",
			Timestamp: time.Now().UTC(),
			Content:   fmt.Sprintf("summary task_id %q does not match selected task %q, skipping summary apply", summary.TaskID, expectedTaskID),
		})
		return nil
	}
	// Set the expected task_id if missing, then apply
	if summary.TaskID == "" {
		summary.TaskID = expectedTaskID
	}
	return l.maybeApplySummary(summary, logWriter)
}

// maybeApplySummary applies the summary if configured, logging any errors.
func (l *Loop) maybeApplySummary(summary *agents.Summary, logWriter agents.LogWriter) error {
	if !l.cfg.ApplySummary || summary == nil {
		return nil
	}
	if err := l.applySummary(summary); err != nil {
		_ = logWriter.Write(agents.LogEvent{
			Type:      "error",
			Timestamp: time.Now().UTC(),
			Content:   fmt.Sprintf("apply summary: %v", err),
		})
		return fmt.Errorf("apply summary: %w", err)
	}
	return nil
}

// lastMessagePath returns the path for a last message file.
func (l *Loop) lastMessagePath(label string) string {
	if l.runLogger == nil {
		return ""
	}
	return l.runLogger.LastMessagePath(label)
}

// markTaskDoing marks a task as doing and saves the todo file.
func (l *Loop) markTaskDoing(taskID string) error {
	l.todoMu.Lock()
	defer l.todoMu.Unlock()
	if err := l.todoFile.SetTaskDoing(taskID); err != nil {
		return fmt.Errorf("mark task doing: %w", err)
	}
	return l.saveTodoLocked()
}

// markTaskBlocked marks a task as blocked and saves the todo file.
func (l *Loop) markTaskBlocked(taskID string) error {
	l.todoMu.Lock()
	defer l.todoMu.Unlock()
	_ = l.todoFile.SetTaskStatus(taskID, todo.StatusBlocked)
	_ = l.saveTodoLocked()
	return nil
}

// buildAgentConfigFromConfig creates an agent configuration from a config object.
// Used by runAgent, bootstrap, and repair flows.
func buildAgentConfigFromConfig(cfg *config.Config, agentType, workDir string) agents.Config {
	return agents.Config{
		Binary:          cfg.GetAgentBinary(agentType),
		Model:           cfg.GetAgentModel(agentType),
		Reasoning:       cfg.GetAgentReasoning(agentType),
		Args:            cfg.GetAgentArgs(agentType),
		PromptFormat:    cfg.GetAgentPromptFormat(agentType),
		Parser:          cfg.GetAgentParser(agentType),
		WorkDir:         workDir,
		LastMessagePath: "", // Set by caller when needed
	}
}

// Exported methods for parallel execution support.

// TodoPath returns the path to the todo file.
func (l *Loop) TodoPath() string {
	return l.todoPath
}

// SchemaPath returns the path to the schema file.
func (l *Loop) SchemaPath() string {
	return l.schemaPath
}

// WorkDir returns the working directory.
func (l *Loop) WorkDir() string {
	return l.workDir
}

// RenderPrompt renders a prompt with the given data.
func (l *Loop) RenderPrompt(promptName string, data prompts.Data) (string, error) {
	return l.renderer.Render(promptName, data)
}

// MultiLogWriter returns a log writer that writes to both log file and console.
func (l *Loop) MultiLogWriter() agents.LogWriter {
	return l.multiLogWriter()
}

// RunAgent runs an agent with the given parameters.
func (l *Loop) RunAgent(ctx context.Context, agentType, prompt, label string, logWriter agents.LogWriter) (*agents.Summary, error) {
	return l.runAgent(ctx, agentType, prompt, label, logWriter)
}

// Status represents a status update for TUI monitoring.
type Status struct {
	Iteration int
	TaskID    string
	Status    string
	Message   string
	Error     error
}

// RunWithStatus executes the main loop and sends status updates to the channel.
func (l *Loop) RunWithStatus(ctx context.Context, statusCh chan<- Status) error {
	defer close(statusCh)

	if l.runLogger != nil {
		defer l.runLogger.Close()
	}

	for i := 1; i <= l.cfg.MaxIterations; i++ {
		// Check context
		if ctx.Err() != nil {
			statusCh <- Status{Error: ctx.Err()}
			return ctx.Err()
		}

		// Select task
		task := l.todoFile.SelectTask()
		if task == nil {
			// No tasks found - run review pass
			statusCh <- Status{Iteration: i, Status: "review", Message: "Running review pass..."}
			if err := l.runReview(ctx, i); err != nil {
				statusCh <- Status{Iteration: i, Error: err}
				return fmt.Errorf("review pass: %w", err)
			}
			// Check if any tasks were added
			task = l.todoFile.SelectTask()
			if task == nil {
				// Still no tasks - add project-done marker
				statusCh <- Status{Iteration: i, Status: "done", Message: "All tasks complete"}
				l.addProjectDoneMarker()
				break
			}
			continue
		}

		// Send status update
		statusCh <- Status{Iteration: i, TaskID: task.ID, Status: "starting", Message: "Starting: " + task.Title}

		// Run iteration
		if err := l.runIteration(ctx, i, task); err != nil {
			statusCh <- Status{Iteration: i, TaskID: task.ID, Error: err}
			return fmt.Errorf("iteration %d: %w", i, err)
		}

		statusCh <- Status{Iteration: i, TaskID: task.ID, Status: "complete", Message: "Complete: " + task.Title}

		// Delay between iterations
		if l.cfg.LoopDelaySeconds > 0 {
			select {
			case <-ctx.Done():
				statusCh <- Status{Error: ctx.Err()}
				return ctx.Err()
			case <-time.After(time.Duration(l.cfg.LoopDelaySeconds) * time.Second):
			}
		}
	}

	return nil
}

// RunParallel executes the loop with parallel task execution.
func (l *Loop) RunParallel(ctx context.Context) error {
	// Import parallel package to avoid import cycle
	// This is a minimal implementation that uses the worker pool pattern
	return l.runParallelBasic(ctx)
}

// runParallelBasic implements basic parallel execution without full dependency
// on the parallel package to avoid circular imports.
func (l *Loop) runParallelBasic(ctx context.Context) error {
	// For now, implement a simple parallel execution model
	// Run up to maxTasks tasks concurrently per iteration
	maxTasks := l.cfg.Parallel.MaxTasks
	if maxTasks <= 0 {
		maxTasks = 4 // Default to 4 concurrent tasks
	}

	for i := 1; i <= l.cfg.MaxIterations; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		// Select multiple tasks for parallel execution
		tasks := l.selectMultipleTasks(maxTasks)
		if len(tasks) == 0 {
			// No tasks available - run review pass
			done, err := l.runReviewAndMaybeFinish(ctx, i)
			if err != nil {
				return err
			}
			if done {
				break
			}
			continue
		}

		// Execute tasks in parallel
		if err := l.executeTasksParallel(ctx, i, tasks); err != nil {
			return fmt.Errorf("parallel iteration %d: %w", i, err)
		}

		if err := l.delayBetweenIterations(ctx); err != nil {
			return err
		}
	}

	return nil
}

// selectMultipleTasks selects up to n tasks for parallel execution.
// This is a simplified version that will be replaced by the parallel.TaskSelector.
func (l *Loop) selectMultipleTasks(n int) []*todo.Task {
	var ready []*todo.Task
	for i := range l.todoFile.Tasks {
		task := &l.todoFile.Tasks[i]
		// Check if dependencies are satisfied
		if l.todoFile.DependenciesSatisfied(task) && task.Status != todo.StatusDone {
			ready = append(ready, task)
		}
	}

	// Sort by priority (lower first), then by ID
	sort.Slice(ready, func(i, j int) bool {
		if ready[i].Priority != ready[j].Priority {
			return ready[i].Priority < ready[j].Priority
		}
		return todo.CompareIDs(ready[i].ID, ready[j].ID)
	})

	if n > 0 && n < len(ready) {
		return ready[:n]
	}
	return ready
}

// executeTasksParallel executes multiple tasks concurrently.
func (l *Loop) executeTasksParallel(ctx context.Context, iter int, tasks []*todo.Task) error {
	type taskResult struct {
		taskID string
		err    error
	}

	resultCh := make(chan taskResult, len(tasks))
	var wg sync.WaitGroup

	// Create a semaphore for bounded concurrency
	sem := make(chan struct{}, len(tasks))
	if l.cfg.Parallel.MaxTasks > 0 && l.cfg.Parallel.MaxTasks < len(tasks) {
		sem = make(chan struct{}, l.cfg.Parallel.MaxTasks)
	}

	for _, task := range tasks {
		wg.Add(1)
		go func(t *todo.Task) {
			defer wg.Done()

			// Check context before acquiring semaphore to avoid starting work if already cancelled
			select {
			case <-ctx.Done():
				resultCh <- taskResult{taskID: t.ID, err: ctx.Err()}
				return
			default:
			}

			// Acquire semaphore slot
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				resultCh <- taskResult{taskID: t.ID, err: ctx.Err()}
				return
			}

			// Check context again after acquiring semaphore
			if ctx.Err() != nil {
				resultCh <- taskResult{taskID: t.ID, err: ctx.Err()}
				return
			}

			// Mark task as doing
			if err := l.markTaskDoing(t.ID); err != nil {
				resultCh <- taskResult{taskID: t.ID, err: err}
				return
			}

			// Run the iteration
			if err := l.runIteration(ctx, iter, t); err != nil {
				_ = l.markTaskBlocked(t.ID)
				resultCh <- taskResult{taskID: t.ID, err: err}
				return
			}

			resultCh <- taskResult{taskID: t.ID, err: nil}
		}(task)
	}

	// Wait for all tasks to complete
	go func() {
		wg.Wait()
		close(resultCh)
	}()

	// Collect results
	var errors []error
	for result := range resultCh {
		if result.err != nil {
			if l.cfg.Parallel.FailFast {
				return fmt.Errorf("task %s failed (fail-fast): %w", result.taskID, result.err)
			}
			errors = append(errors, fmt.Errorf("task %s: %w", result.taskID, result.err))
		}
	}

	if len(errors) > 0 {
		return fmt.Errorf("%d tasks failed: %v", len(errors), errors[0])
	}

	return nil
}
