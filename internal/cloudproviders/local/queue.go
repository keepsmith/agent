//go:build local

package local

import (
	"sync"

	"github.com/google/uuid"

	"github.com/stackforger/agent/internal/types"
)

// actionQueue is a simple thread-safe queue for node actions.
type actionQueue struct {
	mu    sync.Mutex
	queue []action
}

// Push pushes an action onto the queue. It is safe to call from multiple goroutines.
func (q *actionQueue) Push(actionType types.ActionType, body string) {
	q.mu.Lock()
	q.queue = append(q.queue, action{
		id:         uuid.NewString(),
		actionType: actionType,
		body:       body,
	})
	q.mu.Unlock()
}

// Pop pops an action from the queue. It is safe to call from multiple goroutines.
func (q *actionQueue) Pop() (action, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if len(q.queue) == 0 {
		return action{}, false
	}

	var ea action
	ea, q.queue = q.queue[0], q.queue[1:]
	return ea, true
}
