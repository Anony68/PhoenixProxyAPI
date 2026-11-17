package chatgptweb

import (
	"container/list"
	"sync"
	"time"
)

const (
	continuationStoreCapacity = 10000
	continuationStoreTTL      = 24 * time.Hour
)

// DefaultContinuationStore is shared by response execution and request auth pinning.
var DefaultContinuationStore = NewContinuationStore(time.Now)

// ClientState is the durable per-conversation client identity needed to continue a turn.
type ClientState struct {
	DeviceID  string
	SessionID string
	UserAgent string
	CallNames map[string]string
}

// Continuation stores the auth-pinned conversation pointers for previous_response_id.
type Continuation struct {
	AuthID          string
	ConversationID  string
	ParentMessageID string
	ClientState     ClientState
	ExpiresAt       time.Time
}

type continuationEntry struct {
	id    string
	state Continuation
}

// ContinuationStore is a process-local LRU map of previous_response_id values.
type ContinuationStore struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]*list.Element
	order   *list.List
}

// NewContinuationStore creates an empty store. GetCurrent uses the shared clock;
// Put and Get retain explicit timestamps for deterministic fixture setup.
func NewContinuationStore(now func() time.Time) *ContinuationStore {
	if now == nil {
		now = time.Now
	}
	return &ContinuationStore{
		now:     now,
		entries: make(map[string]*list.Element, continuationStoreCapacity),
		order:   list.New(),
	}
}

// Put stores state under id, sets a 24-hour expiry from now, and refreshes LRU recency.
func (s *ContinuationStore) Put(id string, state Continuation, now time.Time) {
	if s == nil || id == "" {
		return
	}
	state.ExpiresAt = now.Add(continuationStoreTTL)
	if state.ClientState.CallNames != nil {
		names := make(map[string]string, len(state.ClientState.CallNames))
		for k, v := range state.ClientState.CallNames {
			names[k] = v
		}
		state.ClientState.CallNames = names
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if elem, ok := s.entries[id]; ok {
		elem.Value = continuationEntry{id: id, state: state}
		s.order.MoveToFront(elem)
		return
	}
	elem := s.order.PushFront(continuationEntry{id: id, state: state})
	s.entries[id] = elem
	for s.order.Len() > continuationStoreCapacity {
		oldest := s.order.Back()
		if oldest == nil {
			break
		}
		entry := oldest.Value.(continuationEntry)
		delete(s.entries, entry.id)
		s.order.Remove(oldest)
	}
}

// Get returns a non-expired continuation and refreshes its LRU recency.
func (s *ContinuationStore) Get(id string, now time.Time) (Continuation, bool) {
	if s == nil || id == "" {
		return Continuation{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	elem, ok := s.entries[id]
	if !ok {
		return Continuation{}, false
	}
	entry := elem.Value.(continuationEntry)
	if !entry.state.ExpiresAt.After(now) {
		delete(s.entries, id)
		s.order.Remove(elem)
		return Continuation{}, false
	}
	s.order.MoveToFront(elem)
	out := entry.state
	if out.ClientState.CallNames != nil {
		names := make(map[string]string, len(out.ClientState.CallNames))
		for k, v := range out.ClientState.CallNames {
			names[k] = v
		}
		out.ClientState.CallNames = names
	}
	return out, true
}

// GetCurrent resolves a continuation using the store's shared clock.
func (s *ContinuationStore) GetCurrent(id string) (Continuation, bool) {
	if s == nil {
		return Continuation{}, false
	}
	now := s.now
	if now == nil {
		now = time.Now
	}
	return s.Get(id, now())
}
