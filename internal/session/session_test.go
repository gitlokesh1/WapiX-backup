package session

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// Nakli store — CreateInstance aur health monitor ke raaste ke liye.
type fakeStore struct {
	customer  *store.Customer
	count     int
	created   int
	instances map[string]*store.Instance
	// disconnectLogs LogDisconnect se darj hue record hain.
	disconnectLogs []store.DisconnectLog
	// chat itihaas (chat_test.go) — download goroutine bhi likh
	// sakta hai, isliye mutex.
	chatMu    sync.Mutex
	chatMsgs  []store.ChatMessage
	chatNames map[string]string
}

func (f *fakeStore) GetCustomer(_ context.Context, id string) (*store.Customer, error) {
	if f.customer == nil || f.customer.ID != id {
		return nil, store.ErrNotFound
	}
	return f.customer, nil
}
func (f *fakeStore) CountInstances(context.Context, string) (int, error) { return f.count, nil }
func (f *fakeStore) CreateInstance(_ context.Context, customerID, name string) (*store.Instance, error) {
	f.created++
	f.count++
	return &store.Instance{ID: "inst-1", CustomerID: customerID, Name: name, State: StateCreated}, nil
}
func (f *fakeStore) GetInstance(_ context.Context, id string) (*store.Instance, error) {
	if inst, ok := f.instances[id]; ok {
		return inst, nil
	}
	return nil, store.ErrNotFound
}
func (f *fakeStore) ListInstances(context.Context, string) ([]store.Instance, error) {
	out := make([]store.Instance, 0, len(f.instances))
	for _, inst := range f.instances {
		out = append(out, *inst)
	}
	return out, nil
}
func (f *fakeStore) UpdateInstanceStateIf(_ context.Context, id, expectedState, state, phone, adJID, detail string, restrictedUntil *time.Time) (bool, error) {
	inst, ok := f.instances[id]
	if !ok || inst.State != expectedState {
		return false, nil
	}
	inst.State, inst.Detail = state, detail
	inst.RestrictedUntil = restrictedUntil
	if phone != "" {
		inst.Phone = phone
	}
	if adJID != "" {
		inst.ADJID = adJID
	}
	return true, nil
}
func (f *fakeStore) UpdateInstanceState(_ context.Context, id, state, phone, adJID, detail string, restrictedUntil *time.Time) error {
	if inst, ok := f.instances[id]; ok {
		inst.State, inst.Detail = state, detail
		inst.RestrictedUntil = restrictedUntil
		if phone != "" {
			inst.Phone = phone
		}
		if adJID != "" {
			inst.ADJID = adJID
		}
	}
	return nil
}
func (f *fakeStore) DeleteInstance(context.Context, string) error { return nil }
func (f *fakeStore) LogDisconnect(_ context.Context, instanceID string, reasonCode int, detail string) error {
	f.disconnectLogs = append(f.disconnectLogs, store.DisconnectLog{
		InstanceID: instanceID, ReasonCode: reasonCode, Detail: detail,
		CreatedAt: time.Now(),
	})
	return nil
}
func (f *fakeStore) ListAllInstances(context.Context) ([]store.AdminInstance, error) {
	out := make([]store.AdminInstance, 0, len(f.instances))
	for _, inst := range f.instances {
		out = append(out, store.AdminInstance{Instance: *inst})
	}
	return out, nil
}

// Nakli engine — CreateInstance me engine chhoota hi nahi, baaki
// method khali jawab dete hain. Health test ke liye probeErr aur
// call ginati bhi hai (checkOnce ek saath kai goroutine chala sakta
// hai, isliye mutex).
type fakeEngine struct {
	ready        bool
	probeErr     error // set ho to Probe hamesha yahi error dega
	logoutErr    error
	startLinkErr error
	sendMediaErr error
	downloadData []byte // DownloadMedia ka jawab
	downloadErr  error

	mu              sync.Mutex
	probeCalls      int
	connectCalls    int
	disconnectCalls int
	dropCalls       int
	logoutCalls     int
	startLinkCalls  int
}

func (e *fakeEngine) StartLink(context.Context, string, string) (engine.LinkResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.startLinkCalls++
	if e.startLinkErr != nil {
		return engine.LinkResult{}, e.startLinkErr
	}
	return engine.LinkResult{QR: "qr"}, nil
}
func (e *fakeEngine) DropClient(context.Context, string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dropCalls++
	return nil
}
func (e *fakeEngine) Connect(context.Context, string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.connectCalls++
	return nil
}
func (e *fakeEngine) Disconnect(context.Context, string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.disconnectCalls++
	return nil
}
func (e *fakeEngine) Logout(context.Context, string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.logoutCalls++
	return e.logoutErr
}
func (e *fakeEngine) DeleteSession(context.Context, string) error {
	return nil
}
func (e *fakeEngine) SendText(context.Context, string, string, string) (string, error) {
	return "wa-1", nil
}
func (e *fakeEngine) SendMedia(context.Context, string, string, engine.MediaInput) (string, error) {
	if e.sendMediaErr != nil {
		return "", e.sendMediaErr
	}
	return "wa-2", nil
}
func (e *fakeEngine) SendGroupText(context.Context, string, string, string) (string, error) {
	return "wa-3", nil
}
func (e *fakeEngine) SendStatus(context.Context, string, string, *engine.MediaInput) (string, error) {
	return "wa-4", nil
}
func (e *fakeEngine) ListGroups(context.Context, string) ([]engine.Group, error) {
	return nil, nil
}
func (e *fakeEngine) CreateGroup(context.Context, string, string, []string) (*engine.Group, error) {
	return &engine.Group{}, nil
}
func (e *fakeEngine) GroupMembers(context.Context, string, string) ([]engine.GroupMember, error) {
	return nil, nil
}
func (e *fakeEngine) UpdateGroupParticipants(context.Context, string, string, []string, string) ([]engine.GroupMember, error) {
	return nil, nil
}
func (e *fakeEngine) GroupInviteLink(context.Context, string, string, bool) (string, error) {
	return "", nil
}
func (e *fakeEngine) CheckNumbers(context.Context, string, []string) ([]engine.NumberCheck, error) {
	return nil, nil
}
func (e *fakeEngine) DownloadMedia(_ context.Context, _ string, _ *engine.MediaRef) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.downloadErr != nil {
		return nil, e.downloadErr
	}
	return e.downloadData, nil
}
func (e *fakeEngine) IsReady(string) bool { return e.ready }

// Probe ready ke hisaab se jawab deta hai; probeErr set ho to wahi
// error (zombie ka nakli roop).
func (e *fakeEngine) Probe(context.Context, string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.probeCalls++
	if e.probeErr != nil {
		return e.probeErr
	}
	if !e.ready {
		return errors.New("nakli engine: taiyaar nahi hai")
	}
	return nil
}
func (e *fakeEngine) Events() <-chan engine.Event { return make(chan engine.Event) }
func (e *fakeEngine) Close() error                { return nil }

func managerWith(customer *store.Customer, count int) (*Manager, *fakeStore) {
	fs := &fakeStore{customer: customer, count: count, instances: map[string]*store.Instance{}}
	return New(fs, &fakeEngine{}, nil, ""), fs
}

func TestCreateInstanceWithinLimit(t *testing.T) {
	m, fs := managerWith(&store.Customer{
		ID: "c1", Plan: "starter", InstanceLimit: 1, SubscriptionStatus: "active",
	}, 0)
	inst, err := m.CreateInstance(context.Background(), "c1", "Dukaan")
	if err != nil || inst == nil || fs.created != 1 {
		t.Fatalf("instance banna chahiye tha: inst=%v err=%v", inst, err)
	}
}

func TestCreateInstanceLimitReached(t *testing.T) {
	m, fs := managerWith(&store.Customer{
		ID: "c1", Plan: "starter", InstanceLimit: 1, SubscriptionStatus: "active",
	}, 1)
	_, err := m.CreateInstance(context.Background(), "c1", "Doosra")
	if !errors.Is(err, ErrInstanceLimit) || fs.created != 0 {
		t.Fatalf("seema par ErrInstanceLimit chahiye tha, mila: %v", err)
	}
}

func TestCreateInstanceSubscriptionStates(t *testing.T) {
	past := time.Now().AddDate(0, 0, -2) // grace chal rahi
	cases := []struct {
		name     string
		customer *store.Customer
	}{
		{"grace", &store.Customer{ID: "c1", Plan: "business", InstanceLimit: 20,
			SubscriptionStatus: "active", SubscriptionEndsAt: &past}},
		{"suspended", &store.Customer{ID: "c1", Plan: "business", InstanceLimit: 20,
			SubscriptionStatus: "suspended"}},
		{"cancelled", &store.Customer{ID: "c1", Plan: "business", InstanceLimit: 20,
			SubscriptionStatus: "cancelled"}},
	}
	for _, c := range cases {
		m, fs := managerWith(c.customer, 0)
		_, err := m.CreateInstance(context.Background(), "c1", "Naya")
		if !errors.Is(err, ErrSubscription) || fs.created != 0 {
			t.Fatalf("%s: ErrSubscription chahiye tha, mila: %v", c.name, err)
		}
	}
}

func TestNormalizeKind(t *testing.T) {
	cases := map[string]string{
		"connected":           "connected",
		"logged-out":          "logged_out",
		"instance.restricted": "restricted",
		"message.received":    "message_received",
		" Logged_Out ":        "logged_out",
	}
	for in, want := range cases {
		if got := normalizeKind(in); got != want {
			t.Errorf("normalizeKind(%q) = %q, chahiye %q", in, got, want)
		}
	}
}
