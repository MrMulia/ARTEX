package server

import "github.com/Autumn-27/artex/db"

// ctf reports whether the task runs in ctf mode. The mode is fixed at creation.
func (t *Task) ctf() bool { return t != nil && t.TaskMode == db.TaskModeCTF }

// sealed reports whether the task may never reach a real target.
func (t *Task) sealed() bool { return t != nil && db.SealedTaskMode(t.TaskMode) }

// ctfTask is Task.ctf by task id, false for an unknown task.
func (m *Manager) ctfTask(taskID string) bool {
	if m == nil {
		return false
	}
	t, _ := m.Task(taskID)
	return t.ctf()
}
