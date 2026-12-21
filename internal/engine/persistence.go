package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

var (
	ErrTaskRepository = errors.New("engine task repository error")
)

// TaskRepository manages persistence of autonomous tasks across process restarts.
type TaskRepository interface {
	SaveTask(ctx context.Context, task *TaskRecord) error
	GetTask(ctx context.Context, taskID string) (*TaskRecord, error)
	ListTasks(ctx context.Context, userID string) ([]*TaskRecord, error)
	DeleteTask(ctx context.Context, taskID string) error
}

// MemoryTaskRepository stores tasks in-memory.
type MemoryTaskRepository struct {
	mu    sync.RWMutex
	tasks map[string]*TaskRecord
}

// NewMemoryTaskRepository constructs an in-memory task repository.
func NewMemoryTaskRepository() *MemoryTaskRepository {
	return &MemoryTaskRepository{
		tasks: make(map[string]*TaskRecord),
	}
}

func (m *MemoryTaskRepository) SaveTask(ctx context.Context, task *TaskRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tasks[task.ID] = cloneTask(task)
	return nil
}

func (m *MemoryTaskRepository) GetTask(ctx context.Context, taskID string) (*TaskRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return nil, ErrTaskNotFound
	}
	return cloneTask(t), nil
}

func (m *MemoryTaskRepository) ListTasks(ctx context.Context, userID string) ([]*TaskRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*TaskRecord, 0, len(m.tasks))
	for _, t := range m.tasks {
		if userID == "" || t.UserID == userID {
			out = append(out, cloneTask(t))
		}
	}
	return out, nil
}

func (m *MemoryTaskRepository) DeleteTask(ctx context.Context, taskID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tasks, taskID)
	return nil
}

// FileTaskRepository persists tasks atomically into engine_tasks.json in the data directory.
type FileTaskRepository struct {
	mu       sync.RWMutex
	filePath string
	tasks    map[string]*TaskRecord
}

// NewFileTaskRepository loads existing tasks from disk or initializes a fresh repository.
func NewFileTaskRepository(dataDir string) (*FileTaskRepository, error) {
	if dataDir == "" {
		return nil, errors.New("dataDir cannot be empty")
	}

	fp := filepath.Join(dataDir, "engine_tasks.json")
	repo := &FileTaskRepository{
		filePath: fp,
		tasks:    make(map[string]*TaskRecord),
	}

	raw, err := os.ReadFile(fp)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return repo, nil
		}
		return nil, fmt.Errorf("read engine tasks: %w", err)
	}

	var loaded map[string]*TaskRecord
	if err := json.Unmarshal(raw, &loaded); err != nil {
		// Attempt fallback to .bak
		bakPath := fp + ".bak"
		if bakRaw, bakErr := os.ReadFile(bakPath); bakErr == nil {
			if err := json.Unmarshal(bakRaw, &loaded); err == nil {
				repo.tasks = loaded
				return repo, nil
			}
		}
		return nil, fmt.Errorf("corrupt engine tasks file: %w", err)
	}

	repo.tasks = loaded
	return repo, nil
}

func (f *FileTaskRepository) SaveTask(ctx context.Context, task *TaskRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.tasks[task.ID] = cloneTask(task)
	return f.saveToFileLocked()
}

func (f *FileTaskRepository) GetTask(ctx context.Context, taskID string) (*TaskRecord, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()

	t, ok := f.tasks[taskID]
	if !ok {
		return nil, ErrTaskNotFound
	}
	return cloneTask(t), nil
}

func (f *FileTaskRepository) ListTasks(ctx context.Context, userID string) ([]*TaskRecord, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()

	out := make([]*TaskRecord, 0, len(f.tasks))
	for _, t := range f.tasks {
		if userID == "" || t.UserID == userID {
			out = append(out, cloneTask(t))
		}
	}
	return out, nil
}

func (f *FileTaskRepository) DeleteTask(ctx context.Context, taskID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.tasks, taskID)
	return f.saveToFileLocked()
}

func (f *FileTaskRepository) saveToFileLocked() error {
	data, err := json.MarshalIndent(f.tasks, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal tasks: %w", err)
	}

	tmp := f.filePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write tmp tasks file: %w", err)
	}

	if err := os.Rename(tmp, f.filePath); err != nil {
		return fmt.Errorf("rename tasks file: %w", err)
	}

	// Save backup
	_ = os.WriteFile(f.filePath+".bak", data, 0o600)
	return nil
}
