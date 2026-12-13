package jobs

import (
	"sync"

	"geopulse/internal/store"
)

// Event is one progress update. Tasks holds only the tasks that changed; a
// subscriber that falls behind gets Resync set and should reload the job.
type Event struct {
	Job    *store.Job       `json:"job"`
	Tasks  []store.TaskView `json:"tasks,omitempty"`
	Resync bool             `json:"resync,omitempty"`
}

// broker fans events out to subscribers of one job (or of every job, id 0).
type broker struct {
	mu   sync.Mutex
	subs map[int64]map[chan Event]bool
}

func newBroker() *broker { return &broker{subs: map[int64]map[chan Event]bool{}} }

func (b *broker) subscribe(jobID int64) (<-chan Event, func()) {
	ch := make(chan Event, 64)
	b.mu.Lock()
	if b.subs[jobID] == nil {
		b.subs[jobID] = map[chan Event]bool{}
	}
	b.subs[jobID][ch] = true
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subs[jobID], ch)
		if len(b.subs[jobID]) == 0 {
			delete(b.subs, jobID)
		}
		b.mu.Unlock()
	}
}

func (b *broker) has(jobID int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs[jobID]) > 0 || len(b.subs[0]) > 0
}

func (b *broker) publish(ev Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	send := func(ch chan Event, ev Event) {
		select {
		case ch <- ev:
		default:
			// Full: drop this update and ask the client to reload once.
			select {
			case ch <- Event{Job: ev.Job, Resync: true}:
			default:
			}
		}
	}
	for ch := range b.subs[ev.Job.ID] {
		send(ch, ev)
	}
	for ch := range b.subs[0] {
		send(ch, Event{Job: ev.Job})
	}
}
