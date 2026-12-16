package api

// Billing aur admin panel ke endpoint (docs/architecture.md,
// Section 6 aur 3.8). Payment gateway abhi nahi hai — plan aur
// subscription admin haath se badalta hai.
//
//   - GET  /api/v1/billing/me          customer ka apna plan/haal
//   - GET  /api/v1/admin/overview      server health ke ankde
//   - GET  /api/v1/admin/customers     saare customer usage ke saath
//     (?q=&status=&plan=&expiry= filter chalenge)
//   - GET  /api/v1/admin/customers/export.csv  wahi suchi CSV file me
//   - POST /api/v1/admin/customers     naya customer + pehli API key
//   - PATCH /api/v1/admin/customers/{id}  plan/subscription badlo
//   - GET  /api/v1/admin/instances     saare instance malik ke saath
//
// Admin endpoint sirf WAPIX_ADMIN_KEY se chalte hain; customer ki API
// key se 403 milega.

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gitlokesh1/WapiX/internal/billing"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// requireAdmin jaanchta hai ki request admin key se aayi hai.
func (s *server) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !authFrom(r.Context()).admin {
		writeError(w, http.StatusForbidden, "ye admin ka kaam hai — admin key zaroori hai")
		return false
	}
	return true
}

// subscriptionOf customer ki asal subscription sthiti deta hai.
func subscriptionOf(c *store.Customer) billing.Subscription {
	return billing.Subscription{
		StoredStatus: c.SubscriptionStatus,
		EndsAt:       c.SubscriptionEndsAt,
		GraceEndsAt:  c.GraceEndsAt,
	}
}

// customerJSON customer ka API roop hai — plan, seema, istemal aur
// subscription ki asal sthiti karan ke saath.
func customerJSON(c *store.Customer, used, connected int) map[string]any {
	sub := subscriptionOf(c)
	status := sub.EffectiveStatus(time.Now())
	out := map[string]any{
		"id":                  c.ID,
		"name":                c.Name,
		"email":               c.Email,
		"plan":                c.Plan,
		"instance_limit":      c.EffectiveInstanceLimit(),
		"plan_instance_limit": c.InstanceLimit,
		// Custom seema: null = plan wali seema chal rahi hai.
		"custom_instance_limit": nil,
		"instances_used":        used,
		"instances_connected":   connected,
		"subscription_status":   status,
		"created_at":            c.CreatedAt,
		// Rate limit: null = default (120 request/min,
		// 30 message/min).
		"requests_per_minute": nil,
		"messages_per_minute": nil,
		"has_profile_photo":   c.HasProfilePhoto,
	}
	if c.ProfilePhotoUpdatedAt != nil {
		out["profile_photo_updated_at"] = c.ProfilePhotoUpdatedAt.UTC().Format(time.RFC3339)
	} else {
		out["profile_photo_updated_at"] = nil
	}
	if c.RequestsPerMinute != nil {
		out["requests_per_minute"] = *c.RequestsPerMinute
	}
	if c.MessagesPerMinute != nil {
		out["messages_per_minute"] = *c.MessagesPerMinute
	}
	if c.CustomInstanceLimit != nil {
		out["custom_instance_limit"] = *c.CustomInstanceLimit
	}
	if c.SubscriptionEndsAt != nil {
		out["subscription_ends_at"] = c.SubscriptionEndsAt.UTC().Format(time.RFC3339)
	} else {
		out["subscription_ends_at"] = nil
	}
	// Grace hamesha ends-date + 7 din se banti hai (billing.GraceEnd);
	// DB me padi purani grace-date kabhi nahi dikhayi jaati.
	if c.SubscriptionEndsAt != nil {
		out["grace_ends_at"] = sub.GraceEnd().UTC().Format(time.RFC3339)
	} else {
		out["grace_ends_at"] = nil
	}
	return out
}

// billingMe: GET /api/v1/billing/me — customer apna plan dekhe.
func (s *server) billingMe(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "billing/plan dekhna") {
		return
	}
	auth := authFrom(r.Context())
	customer, err := s.deps.DB.GetCustomer(r.Context(), auth.customerID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "customer nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: billing customer padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "plan ki jaankari nahi mil payi")
		return
	}
	used, err := s.deps.DB.CountInstances(r.Context(), auth.customerID)
	if err != nil {
		log.Printf("api: billing instance ginna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "plan ki jaankari nahi mil payi")
		return
	}
	connected, err := s.deps.DB.CountConnectedInstances(r.Context(), auth.customerID)
	if err != nil {
		log.Printf("api: billing connected ginna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "plan ki jaankari nahi mil payi")
		return
	}
	out := customerJSON(customer, used, connected)
	out["plans"] = billing.Plans
	writeJSON(w, http.StatusOK, out)
}

// adminOverview: GET /api/v1/admin/overview — server health.
func (s *server) adminOverview(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	o, err := s.deps.DB.Overview(r.Context())
	if err != nil {
		log.Printf("api: admin overview fail: %v", err)
		writeError(w, http.StatusInternalServerError, "server health nahi mil payi")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"customers":              o.Customers,
		"instances":              o.Instances,
		"instances_by_state":     o.InstancesByState,
		"instances_connected":    o.InstancesByState["connected"],
		"instances_restricted":   o.InstancesByState["restricted"],
		"instances_logged_out":   o.InstancesByState["logged-out"],
		"instances_disconnected": o.InstancesByState["disconnected"],
		"queue_queued":           o.QueueQueued,
		"queue_sending":          o.QueueSending,
		"queue_total":            o.QueueQueued + o.QueueSending,
		"messages_sent":          o.MessagesSent,
		"messages_failed":        o.MessagesFailed,
		"disconnects_last_24h":   o.DisconnectsLast24h,
		"plans":                  billing.Plans,
	})
}

// customerListFilter admin customer suchi/CSV ke filter hain;
// khali field = wo filter nahi (bina param purana vyavhaar).
type customerListFilter struct {
	query  string // naam/email me khoj
	status string // asal sthiti: active/grace/suspended/cancelled
	plan   string // starter/growth/business
	expiry string // expiring_7/expiring_30/expired/no_expiry
}

// capRunes shabd ko zyada se zyada n akshar tak kaat deta hai —
// khoj-shabd bekaar bada hokar query bhari na kare.
func capRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// parseCustomerListFilter query param jaanchta hai. Galat enum
// moolya par 400 likhkar ok=false deta hai.
func parseCustomerListFilter(w http.ResponseWriter, r *http.Request) (customerListFilter, bool) {
	q := r.URL.Query()
	f := customerListFilter{
		query:  capRunes(strings.TrimSpace(q.Get("q")), 200),
		status: strings.ToLower(strings.TrimSpace(q.Get("status"))),
		plan:   strings.ToLower(strings.TrimSpace(q.Get("plan"))),
		expiry: strings.ToLower(strings.TrimSpace(q.Get("expiry"))),
	}
	switch f.status {
	case "", billing.StatusActive, billing.StatusGrace,
		billing.StatusSuspended, billing.StatusCancelled:
	default:
		writeError(w, http.StatusBadRequest, "status filter active, grace, suspended ya cancelled me se ek hona chahiye")
		return customerListFilter{}, false
	}
	if f.plan != "" {
		if _, ok := billing.PlanByID(f.plan); !ok {
			writeError(w, http.StatusBadRequest, "plan starter, growth ya business me se ek hona chahiye")
			return customerListFilter{}, false
		}
	}
	switch f.expiry {
	case "", "expiring_7", "expiring_30", "expired", "no_expiry":
	default:
		writeError(w, http.StatusBadRequest, "expiry filter expiring_7, expiring_30, expired ya no_expiry me se ek hona chahiye")
		return customerListFilter{}, false
	}
	return f, true
}

// describe audit ke liye lage filter ginata hai. Khoj-shabd ka
// moolya kabhi nahi likha jaata (usme email ho sakta hai) — sirf
// "q=set"; baaki enum moolya surakshit hain.
func (f customerListFilter) describe() string {
	parts := []string{}
	if f.query != "" {
		parts = append(parts, "q=set")
	}
	if f.status != "" {
		parts = append(parts, "status="+f.status)
	}
	if f.plan != "" {
		parts = append(parts, "plan="+f.plan)
	}
	if f.expiry != "" {
		parts = append(parts, "expiry="+f.expiry)
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, " ")
}

// customerMatchesStatus batata hai ki customer ki asal sthiti
// (wahi jo customerJSON dikhata hai) filter se milti hai ya nahi.
func customerMatchesStatus(c *store.Customer, status string, now time.Time) bool {
	if status == "" {
		return true
	}
	return subscriptionOf(c).EffectiveStatus(now) == status
}

// customerMatchesExpiry subscription khatm hone ki taarikh ko
// expiry-window se milata hai:
//   - expiring_7:  ends_at (now, now+7 din] me
//   - expiring_30: ends_at (now, now+30 din] me
//   - expired:     ends_at <= now
//   - no_expiry:   ends_at hai hi nahi
func customerMatchesExpiry(endsAt *time.Time, expiry string, now time.Time) bool {
	switch expiry {
	case "":
		return true
	case "no_expiry":
		return endsAt == nil
	case "expired":
		return endsAt != nil && !endsAt.After(now)
	case "expiring_7":
		return endsAt != nil && endsAt.After(now) &&
			!endsAt.After(now.AddDate(0, 0, 7))
	case "expiring_30":
		return endsAt != nil && endsAt.After(now) &&
			!endsAt.After(now.AddDate(0, 0, 30))
	}
	return false
}

// filteredCustomers filter ke hisaab se customer laata hai:
// khoj-shabd aur plan SQL me, asal sthiti aur expiry-window Go
// me (billing ke niyam panel wale hi rahein). now ek hi samay
// dono jaanchon me chalta hai.
func (s *server) filteredCustomers(r *http.Request, f customerListFilter, now time.Time) ([]store.CustomerUsage, error) {
	usage, err := s.deps.DB.ListCustomersUsageFiltered(r.Context(),
		store.CustomerFilter{Query: f.query, Plan: f.plan})
	if err != nil {
		return nil, err
	}
	out := make([]store.CustomerUsage, 0, len(usage))
	for i := range usage {
		c := &usage[i].Customer
		if customerMatchesStatus(c, f.status, now) &&
			customerMatchesExpiry(c.SubscriptionEndsAt, f.expiry, now) {
			out = append(out, usage[i])
		}
	}
	return out, nil
}

// adminListCustomers: GET /api/v1/admin/customers
// ?q=&status=&plan=&expiry= filter chalenge; bina param purana
// vyavhaar aur wahi jawab-roop ({customers, plans}).
func (s *server) adminListCustomers(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	filter, ok := parseCustomerListFilter(w, r)
	if !ok {
		return
	}
	usage, err := s.filteredCustomers(r, filter, time.Now())
	if err != nil {
		log.Printf("api: admin customer suchi fail: %v", err)
		writeError(w, http.StatusInternalServerError, "customer suchi nahi mil payi")
		return
	}
	out := make([]map[string]any, 0, len(usage))
	for i := range usage {
		out = append(out, customerJSON(&usage[i].Customer,
			usage[i].InstanceCount, usage[i].ConnectedCount))
	}
	writeJSON(w, http.StatusOK, map[string]any{"customers": out, "plans": billing.Plans})
}

// csvCell spreadsheet formula-injection rokta hai: =, +, -, @,
// tab ya CR se shuru hone wale cell ke aage ' lag jaata hai, taaki
// Excel/Sheets use formula na samjhe (naam "=SUM(...)" ho to bhi).
func csvCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

// customerCSVHeader CSV ke column hain, isi kram me.
var customerCSVHeader = []string{
	"id", "name", "email", "plan", "subscription_status",
	"subscription_ends_at", "grace_ends_at", "instance_limit",
	"instances_used", "instances_connected",
	"requests_per_minute", "messages_per_minute", "created_at",
}

// customerCSVRow ek customer ki CSV pankti banata hai. Khali
// moolya (taarikh/rate-limit na ho) khali cell rehta hai; samay
// RFC3339 (UTC) me hai; sthiti asal (effective) wali hai.
func customerCSVRow(u *store.CustomerUsage, now time.Time) []string {
	c := &u.Customer
	sub := subscriptionOf(c)
	endsAt, graceEndsAt := "", ""
	if c.SubscriptionEndsAt != nil {
		endsAt = c.SubscriptionEndsAt.UTC().Format(time.RFC3339)
		graceEndsAt = sub.GraceEnd().UTC().Format(time.RFC3339)
	}
	rate := func(v *int) string {
		if v == nil {
			return ""
		}
		return strconv.Itoa(*v)
	}
	row := []string{
		c.ID,
		c.Name,
		c.Email,
		c.Plan,
		sub.EffectiveStatus(now),
		endsAt,
		graceEndsAt,
		strconv.Itoa(c.EffectiveInstanceLimit()),
		strconv.Itoa(u.InstanceCount),
		strconv.Itoa(u.ConnectedCount),
		rate(c.RequestsPerMinute),
		rate(c.MessagesPerMinute),
		c.CreatedAt.UTC().Format(time.RFC3339),
	}
	for i := range row {
		row[i] = csvCell(row[i])
	}
	return row
}

// writeCustomersCSV BOM + header + panktiyaan likhta hai. BOM se
// Excel Hindi/Chinese naam sahi aksharon me kholta hai.
func writeCustomersCSV(out io.Writer, usage []store.CustomerUsage, now time.Time) error {
	if _, err := io.WriteString(out, "\xef\xbb\xbf"); err != nil {
		return err
	}
	w := csv.NewWriter(out)
	if err := w.Write(customerCSVHeader); err != nil {
		return err
	}
	for i := range usage {
		if err := w.Write(customerCSVRow(&usage[i], now)); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

// adminExportCustomersCSV: GET /api/v1/admin/customers/export.csv
// Suchi wale hi filter (?q=&status=&plan=&expiry=) chalte hain;
// jawab CSV file hai. Export audit log me darj hota hai.
func (s *server) adminExportCustomersCSV(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	filter, ok := parseCustomerListFilter(w, r)
	if !ok {
		return
	}
	now := time.Now()
	usage, err := s.filteredCustomers(r, filter, now)
	if err != nil {
		log.Printf("api: admin customer CSV fail: %v", err)
		writeError(w, http.StatusInternalServerError, "customer suchi nahi mil payi")
		return
	}
	filename := "wapix-customers-" + now.UTC().Format("20060102") + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		`attachment; filename="`+filename+`"`)
	w.WriteHeader(http.StatusOK)
	if err := writeCustomersCSV(w, usage, now); err != nil {
		// Status ja chuka hai; adhoori file log me dikhegi.
		log.Printf("api: admin customer CSV likhna fail: %v", err)
		return
	}
	s.audit(r, "customer.export_csv", "customers",
		fmt.Sprintf("count=%d filters=%s", len(usage), filter.describe()))
}

// adminCreateCustomer: POST /api/v1/admin/customers
// {name, plan, subscription_ends_at?} — customer ke saath pehli API
// key bhi banti hai aur sirf yahi ek baar dikhti hai.
func (s *server) adminCreateCustomer(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var body struct {
		Name               string  `json:"name"`
		Plan               string  `json:"plan"`
		SubscriptionEndsAt *string `json:"subscription_ends_at"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "customer ka naam zaroori hai")
		return
	}
	plan, ok := billing.PlanByID(strings.TrimSpace(body.Plan))
	if !ok {
		writeError(w, http.StatusBadRequest, "plan starter, growth ya business me se ek hona chahiye")
		return
	}
	// Taarikh pehle jaancho — galat taarikh par aadha customer
	// bankar latka na rahe (pehle customer banta tha, phir 400).
	var endsAt *time.Time
	if body.SubscriptionEndsAt != nil && strings.TrimSpace(*body.SubscriptionEndsAt) != "" {
		ends, err := parseTime(*body.SubscriptionEndsAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "subscription_ends_at sahi taarikh (RFC3339) honi chahiye")
			return
		}
		endsAt = &ends
	}
	customer, err := s.deps.DB.CreateCustomer(r.Context(), name, plan.ID, plan.InstanceLimit)
	if err != nil {
		log.Printf("api: admin customer banana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "customer nahi ban paya")
		return
	}
	if endsAt != nil {
		customer, err = s.deps.DB.UpdateCustomerPlan(r.Context(), customer.ID,
			store.PlanUpdate{EndsAt: endsAt})
		if err != nil {
			log.Printf("api: admin customer taarikh lagana fail: %v", err)
			writeError(w, http.StatusInternalServerError, "subscription ki taarikh nahi lag payi")
			return
		}
	}
	plain, _, err := s.deps.DB.CreateAPIKey(r.Context(), customer.ID, nil, "pehli key")
	if err != nil {
		log.Printf("api: admin customer key banana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "customer ban gaya par API key nahi bani")
		return
	}
	s.audit(r, "customer.create", customer.ID,
		"name="+customer.Name+" plan="+customer.Plan)
	out := customerJSON(customer, 0, 0)
	out["api_key"] = plain // sirf ek baar; DB me sirf hash hai
	writeJSON(w, http.StatusCreated, out)
}

// adminUpdateCustomer: PATCH /api/v1/admin/customers/{id}
// {plan?, subscription_status?, subscription_ends_at?, grace_ends_at?,
// name?, email?}
// Taarikh khali string do to wo saaf ho jayegi. Plan badalne par seema
// naye plan ki ho jati hai. Naam 1–80 akshar; email chhote akshar me
// normalize hota hai, doosre customer se takraav par 409
// (code email_taken). Email asal me badle to customer ke saare login
// session band ho jaate hain (API key bani rehti hai) aur audit log
// me darj hota hai.
func (s *server) adminUpdateCustomer(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var body struct {
		Plan               *string `json:"plan"`
		SubscriptionStatus *string `json:"subscription_status"`
		SubscriptionEndsAt *string `json:"subscription_ends_at"`
		GraceEndsAt        *string `json:"grace_ends_at"`
		Name               *string `json:"name"`
		Email              *string `json:"email"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	// Naam/email ki jaanch sabse pehle — galat ho to kuch bhi
	// nahi badlega (plan bhi nahi).
	var profileName, profileEmail *string
	if body.Name != nil {
		name, valid := validProfileName(*body.Name)
		if !valid {
			writeErrorCode(w, http.StatusBadRequest, "name_invalid",
				"naam 1 se 80 akshar ke beech rakhein")
			return
		}
		profileName = &name
	}
	if body.Email != nil {
		email, valid := validProfileEmail(*body.Email)
		if !valid {
			writeError(w, http.StatusBadRequest, "email sahi nahi lag raha")
			return
		}
		profileEmail = &email
	}
	var update store.PlanUpdate
	if body.Plan != nil {
		plan, ok := billing.PlanByID(strings.TrimSpace(*body.Plan))
		if !ok {
			writeError(w, http.StatusBadRequest, "plan starter, growth ya business me se ek hona chahiye")
			return
		}
		update.Plan = &plan.ID
		limit := plan.InstanceLimit
		update.InstanceLimit = &limit
	}
	if body.SubscriptionStatus != nil {
		status := strings.TrimSpace(*body.SubscriptionStatus)
		if !billing.ValidStoredStatus(status) {
			writeError(w, http.StatusBadRequest, "subscription_status active, suspended ya cancelled hona chahiye (grace taarikh se banti hai)")
			return
		}
		update.Status = &status
	}
	endsChanged := body.SubscriptionEndsAt != nil
	if endsChanged {
		if strings.TrimSpace(*body.SubscriptionEndsAt) == "" {
			update.ClearEnds = true
		} else {
			ends, err := parseTime(*body.SubscriptionEndsAt)
			if err != nil {
				writeError(w, http.StatusBadRequest, "subscription_ends_at sahi taarikh (RFC3339) honi chahiye")
				return
			}
			update.EndsAt = &ends
		}
	}
	if body.GraceEndsAt != nil && strings.TrimSpace(*body.GraceEndsAt) != "" {
		grace, err := parseTime(*body.GraceEndsAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "grace_ends_at sahi taarikh (RFC3339) honi chahiye")
			return
		}
		// Grace-date ends-date ke baad aur uske 7 din ke andar hi
		// ho sakti hai. Ends-date is request me badli ho to nayi
		// wali, warna DB wali ends-date se jaancho.
		var effectiveEnds *time.Time
		if endsChanged {
			effectiveEnds = update.EndsAt // saaf ki gayi ho to nil
		} else {
			cur, err := s.deps.DB.GetCustomer(r.Context(), r.PathValue("id"))
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "customer nahi mila")
				return
			}
			if err != nil {
				log.Printf("api: grace jaanch ke liye customer padhna fail: %v", err)
				writeError(w, http.StatusInternalServerError, "plan nahi badal paya")
				return
			}
			effectiveEnds = cur.SubscriptionEndsAt
		}
		if !billing.ValidGraceWindow(effectiveEnds, &grace) {
			writeError(w, http.StatusBadRequest, "grace_ends_at subscription khatm hone ke baad aur 7 din ke andar honi chahiye")
			return
		}
		update.GraceEndsAt = &grace
	} else if body.GraceEndsAt != nil {
		update.ClearGrace = true
	} else if endsChanged {
		// Ends-date badli to purani stored grace-date saaf karo —
		// grace ab nayi ends-date + 7 din se banti hai, purani
		// taarikh peeche rehkar galat haal na dikhaye.
		update.ClearGrace = true
	}
	// Saari jaanch ho gayi — ab naam/email lagao. Email takraav
	// yahin pakda jaayega, plan badalne se pehle, taaki 409 par
	// aadha badlav na bache.
	emailChanged := false
	var sessionsRevoked int64
	if profileName != nil || profileEmail != nil {
		_, changed, revoked, err := s.deps.DB.UpdateCustomerProfile(
			r.Context(), r.PathValue("id"), profileName, profileEmail)
		if errors.Is(err, store.ErrEmailTaken) {
			writeErrorCode(w, http.StatusConflict, "email_taken",
				"ye email kisi aur account par hai")
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "customer nahi mila")
			return
		}
		if err != nil {
			log.Printf("api: admin naam/email badalna fail: %v", err)
			writeError(w, http.StatusInternalServerError, "customer nahi badal paya")
			return
		}
		emailChanged, sessionsRevoked = changed, revoked
	}
	customer, err := s.deps.DB.UpdateCustomerPlan(r.Context(), r.PathValue("id"), update)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "customer nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: admin plan badalna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "plan nahi badal paya")
		return
	}
	used, _ := s.deps.DB.CountInstances(r.Context(), customer.ID)
	connected, _ := s.deps.DB.CountConnectedInstances(r.Context(), customer.ID)
	s.audit(r, "customer.update", customer.ID,
		"name="+customer.Name+" plan="+customer.Plan+
			" subscription_status="+customer.SubscriptionStatus)
	if emailChanged {
		s.audit(r, "customer.email_change", customer.ID,
			fmt.Sprintf("email=%s sessions_revoked=%d",
				customer.Email, sessionsRevoked))
	}
	writeJSON(w, http.StatusOK, customerJSON(customer, used, connected))
}

// adminListInstances: GET /api/v1/admin/instances — saare instance,
// malik ke naam/plan ke saath. ?state=restricted|logged_out|
// connected|disconnected filter chalega; bina filter purana
// vyavhaar (sab).
func (s *server) adminListInstances(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	switch state {
	case "":
	case "logged_out":
		state = "logged-out"
	case "restricted", "connected", "disconnected", "logged-out",
		"created", "link-pending", "closed":
	default:
		writeError(w, http.StatusBadRequest, "instance ki sthiti filter sahi nahi hai")
		return
	}
	instances, err := s.deps.DB.ListAllInstancesByState(r.Context(), state)
	if err != nil {
		log.Printf("api: admin instance suchi fail: %v", err)
		writeError(w, http.StatusInternalServerError, "instance suchi nahi mil payi")
		return
	}
	ids := make([]string, 0, len(instances))
	for i := range instances {
		ids = append(ids, instances[i].ID)
	}
	last := s.lastDisconnects(r.Context(), ids)
	out := make([]map[string]any, 0, len(instances))
	for i := range instances {
		row := instanceJSON(&instances[i].Instance, lastDisconnectOf(last, instances[i].ID))
		row["customer_name"] = instances[i].CustomerName
		row["customer_plan"] = instances[i].CustomerPlan
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"instances": out})
}

// parseTime RFC3339 ya sirf taarikh (2027-01-31) dono samajhta hai.
func parseTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02", s)
}

// checkCanSend subscription ki sthiti dekhkar message rokta hai —
// suspended/cancelled par saaf karan ke saath 403. Grace me chalta hai.
func (s *server) checkCanSend(w http.ResponseWriter, r *http.Request, inst *store.Instance) bool {
	customer, err := s.deps.DB.GetCustomer(r.Context(), inst.CustomerID)
	if err != nil {
		log.Printf("api: subscription jaanch ke liye customer padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "subscription ki jaanch nahi ho payi")
		return false
	}
	status := subscriptionOf(customer).EffectiveStatus(time.Now())
	if ok, reason := billing.CanSendMessage(status); !ok {
		writeError(w, http.StatusForbidden, reason)
		return false
	}
	return true
}
