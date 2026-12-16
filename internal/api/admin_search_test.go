package api

// Admin customer khoj/filter/CSV aur audit filter ke test.
// Pure logic wale test hamesha chalte hain; DB wala
// hissa WAPIX_TEST_DATABASE_URL set ho tabhi chalta hai.

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

func TestParseCustomerListFilter(t *testing.T) {
	parse := func(target string) (customerListFilter, int) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		f, ok := parseCustomerListFilter(rec, req)
		if !ok {
			return f, rec.Code
		}
		return f, http.StatusOK
	}

	// Bina param: saare filter khali (purana vyavhaar).
	f, code := parse("/api/v1/admin/customers")
	if code != http.StatusOK || f != (customerListFilter{}) {
		t.Fatalf("bina param filter khali hona chahiye tha: %+v code=%d", f, code)
	}

	// Sahi filter; enum bade akshar me bhi chalenge, q trim hoga.
	f, code = parse("/api/v1/admin/customers?q=%20Ravi%20&status=GRACE&plan=Growth&expiry=expiring_7")
	if code != http.StatusOK || f.query != "Ravi" || f.status != "grace" ||
		f.plan != "growth" || f.expiry != "expiring_7" {
		t.Fatalf("sahi filter parse nahi hua: %+v code=%d", f, code)
	}

	// Har asal sthiti chalegi (grace samet).
	for _, status := range []string{"active", "grace", "suspended", "cancelled"} {
		if _, code := parse("/api/v1/admin/customers?status=" + status); code != http.StatusOK {
			t.Fatalf("status=%s chalna chahiye tha, code=%d", status, code)
		}
	}
	for _, expiry := range []string{"expiring_7", "expiring_30", "expired", "no_expiry"} {
		if _, code := parse("/api/v1/admin/customers?expiry=" + expiry); code != http.StatusOK {
			t.Fatalf("expiry=%s chalna chahiye tha, code=%d", expiry, code)
		}
	}

	// Galat enum par 400.
	for _, target := range []string{
		"/api/v1/admin/customers?status=band",
		"/api/v1/admin/customers?plan=premium",
		"/api/v1/admin/customers?expiry=kal",
	} {
		if _, code := parse(target); code != http.StatusBadRequest {
			t.Fatalf("%s par 400 chahiye tha, code=%d", target, code)
		}
	}

	// Bada q 200 akshar par kat jayega.
	f, code = parse("/api/v1/admin/customers?q=" + strings.Repeat("a", 500))
	if code != http.StatusOK || len([]rune(f.query)) != 200 {
		t.Fatalf("q 200 akshar par katna chahiye tha: len=%d code=%d",
			len([]rune(f.query)), code)
	}

	// Audit varnan me q ka moolya kabhi nahi aayega.
	described := customerListFilter{
		query: "ravi@example.com", status: "grace", plan: "growth",
	}.describe()
	if strings.Contains(described, "ravi@example.com") ||
		!strings.Contains(described, "q=set") ||
		!strings.Contains(described, "status=grace") ||
		!strings.Contains(described, "plan=growth") {
		t.Fatalf("describe galat hai: %q", described)
	}
	if (customerListFilter{}).describe() != "none" {
		t.Fatal("khali filter ka describe none hona chahiye tha")
	}
}

func TestCustomerMatchesExpiry(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time {
		v := now.Add(d)
		return &v
	}
	day := 24 * time.Hour
	cases := []struct {
		ends   *time.Time
		expiry string
		want   bool
	}{
		{nil, "", true},
		{at(day), "", true},
		// expiring_7: (now, now+7 din]
		{at(0), "expiring_7", false},
		{at(time.Second), "expiring_7", true},
		{at(7 * day), "expiring_7", true},
		{at(7*day + time.Second), "expiring_7", false},
		{at(-time.Second), "expiring_7", false},
		{nil, "expiring_7", false},
		// expiring_30: (now, now+30 din]
		{at(8 * day), "expiring_30", true},
		{at(30 * day), "expiring_30", true},
		{at(30*day + time.Second), "expiring_30", false},
		{at(0), "expiring_30", false},
		{nil, "expiring_30", false},
		// expired: ends_at <= now
		{at(0), "expired", true},
		{at(-day), "expired", true},
		{at(time.Second), "expired", false},
		{nil, "expired", false},
		// no_expiry
		{nil, "no_expiry", true},
		{at(day), "no_expiry", false},
	}
	for _, tc := range cases {
		if got := customerMatchesExpiry(tc.ends, tc.expiry, now); got != tc.want {
			t.Errorf("ends=%v expiry=%s: mila %v, chahiye tha %v",
				tc.ends, tc.expiry, got, tc.want)
		}
	}
}

func TestCustomerMatchesStatus(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	mk := func(stored string, ends *time.Time) *store.Customer {
		return &store.Customer{SubscriptionStatus: stored, SubscriptionEndsAt: ends}
	}
	at := func(d time.Duration) *time.Time {
		v := now.Add(d)
		return &v
	}
	cases := []struct {
		customer *store.Customer
		status   string
		want     bool
	}{
		{mk("active", nil), "", true},
		{mk("active", nil), "active", true},
		{mk("active", at(day)), "active", true},
		// Khatm hone ke pal par abhi active (billing niyam).
		{mk("active", at(0)), "active", true},
		// Taarikh beet gayi, grace baaki: grace.
		{mk("active", at(-day)), "grace", true},
		{mk("active", at(-day)), "active", false},
		// Grace ke aakhri pal par bhi grace.
		{mk("active", at(-7*day)), "grace", true},
		// Grace bhi beet gayi: suspended.
		{mk("active", at(-7*day-time.Second)), "suspended", true},
		{mk("active", at(-30*day)), "grace", false},
		// Admin ki lagayi sthiti taarikh par jeet-ti hai.
		{mk("suspended", at(30*day)), "suspended", true},
		{mk("suspended", nil), "active", false},
		{mk("cancelled", at(-day)), "cancelled", true},
		{mk("cancelled", at(-day)), "grace", false},
	}
	for _, tc := range cases {
		if got := customerMatchesStatus(tc.customer, tc.status, now); got != tc.want {
			t.Errorf("stored=%s ends=%v status=%s: mila %v, chahiye tha %v",
				tc.customer.SubscriptionStatus, tc.customer.SubscriptionEndsAt,
				tc.status, got, tc.want)
		}
	}
}

func TestCSVCellFormulaGuard(t *testing.T) {
	for _, in := range []string{
		"=SUM(A1:A2)", "+2+2", "-2+2", "@SUM(A1)", "\t=1+1", "\r=1+1",
	} {
		if got := csvCell(in); got != "'"+in {
			t.Errorf("csvCell(%q) = %q, aage ' chahiye tha", in, got)
		}
	}
	for _, in := range []string{"", "Ravi Kumar", "ravi@example.com", "growth", "2026-12-14T10:00:00Z"} {
		if got := csvCell(in); got != in {
			t.Errorf("csvCell(%q) = %q, badalna nahi chahiye tha", in, got)
		}
	}
}

func TestCustomerCSVRowAndWrite(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	ends := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	requests := 240
	usage := []store.CustomerUsage{
		{
			Customer: store.Customer{
				ID: "id-1", Name: "=SUM(A1), \"Ravi\"", Email: "ravi@example.com",
				Plan: "growth", InstanceLimit: 5,
				SubscriptionStatus: "active", SubscriptionEndsAt: &ends,
				CreatedAt:         time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC),
				RequestsPerMinute: &requests,
			},
			InstanceCount: 3, ConnectedCount: 2,
		},
		{
			// Taarikh beet chuki, grace chal rahi; rate limit default.
			Customer: store.Customer{
				ID: "id-2", Name: "Meena", Plan: "starter", InstanceLimit: 1,
				SubscriptionStatus: "active",
				SubscriptionEndsAt: func() *time.Time {
					v := now.AddDate(0, 0, -2)
					return &v
				}(),
				CreatedAt: now,
			},
		},
		{
			// Koi taarikh nahi: ends/grace khali cell.
			Customer: store.Customer{
				ID: "id-3", Name: "Arun", Plan: "business", InstanceLimit: 20,
				SubscriptionStatus: "suspended", CreatedAt: now,
			},
		},
	}

	var buf bytes.Buffer
	if err := writeCustomersCSV(&buf, usage, now); err != nil {
		t.Fatalf("CSV likhna fail: %v", err)
	}
	if !bytes.HasPrefix(buf.Bytes(), []byte("\xef\xbb\xbf")) {
		t.Fatal("CSV BOM se shuru hona chahiye tha")
	}
	records, err := csv.NewReader(bytes.NewReader(buf.Bytes()[3:])).ReadAll()
	if err != nil {
		t.Fatalf("CSV wapas padhna fail: %v", err)
	}
	if len(records) != 4 {
		t.Fatalf("header + 3 pankti chahiye thi, mili %d", len(records))
	}
	if strings.Join(records[0], ",") != strings.Join(customerCSVHeader, ",") {
		t.Fatalf("header galat: %v", records[0])
	}
	// Formula naam ' ke saath, comma/quote CSV niyam se surakshit.
	if records[1][1] != "'=SUM(A1), \"Ravi\"" {
		t.Errorf("formula naam surakshit nahi: %q", records[1][1])
	}
	wantRow1 := []string{
		"id-1", "'=SUM(A1), \"Ravi\"", "ravi@example.com", "growth",
		"active", "2026-12-20T00:00:00Z", "2026-12-27T00:00:00Z",
		"5", "3", "2", "240", "", "2026-12-01T08:30:00Z",
	}
	for i, want := range wantRow1 {
		if records[1][i] != want {
			t.Errorf("pankti1 column %s: mila %q, chahiye tha %q",
				customerCSVHeader[i], records[1][i], want)
		}
	}
	if records[2][4] != "grace" {
		t.Errorf("grace sthiti aani chahiye thi, mili %q", records[2][4])
	}
	if records[2][10] != "" || records[2][11] != "" {
		t.Errorf("default rate limit khali cell hona chahiye tha: %q %q",
			records[2][10], records[2][11])
	}
	if records[3][4] != "suspended" || records[3][5] != "" || records[3][6] != "" {
		t.Errorf("bina taarikh wala customer galat: %v", records[3])
	}
}

func TestParseAuditFilter(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/admin/audit-log?q=%20delete%20&action=customer.delete&actor=admin-key", nil)
	f := parseAuditFilter(req, 50, 10)
	if f.Query != "delete" || f.Action != "customer.delete" ||
		f.Actor != "admin-key" || f.Limit != 50 || f.Offset != 10 {
		t.Fatalf("audit filter parse galat: %+v", f)
	}
	// Bade moolya kat jayenge.
	req = httptest.NewRequest(http.MethodGet,
		"/api/v1/admin/audit-log?q="+strings.Repeat("a", 500)+
			"&action="+strings.Repeat("b", 500)+
			"&actor="+strings.Repeat("c", 500), nil)
	f = parseAuditFilter(req, 50, 0)
	if len([]rune(f.Query)) != 200 || len([]rune(f.Action)) != 100 ||
		len([]rune(f.Actor)) != 200 {
		t.Fatalf("audit filter cap galat: q=%d action=%d actor=%d",
			len([]rune(f.Query)), len([]rune(f.Action)), len([]rune(f.Actor)))
	}
}

// DB wala hissa: khoj-shabd (LIKE vishesh akshar samet), plan
// filter aur audit filter asal PostgreSQL par.
func TestAdminSearchIntegration(t *testing.T) {
	url := os.Getenv("WAPIX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("WAPIX_TEST_DATABASE_URL set nahi hai — DB test chhoda gaya")
	}
	ctx := context.Background()
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatalf("DB khula nahi: %v", err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("migration fail: %v", err)
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())

	ravi, err := db.CreateCustomerAccount(ctx,
		"Ravi 50% Kumar "+suffix, "ravi-"+suffix+"@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, ravi.ID)
	meena, err := db.CreateCustomer(ctx, "Meena "+suffix, "growth", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, meena.ID)

	ids := func(usage []store.CustomerUsage) map[string]bool {
		out := map[string]bool{}
		for _, u := range usage {
			out[u.Customer.ID] = true
		}
		return out
	}

	// Naam me case-insensitive khoj.
	usage, err := db.ListCustomersUsageFiltered(ctx,
		store.CustomerFilter{Query: "ravi 50%"})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(usage); !got[ravi.ID] || got[meena.ID] {
		t.Fatalf("naam khoj galat: %v", got)
	}
	// Email me khoj.
	usage, err = db.ListCustomersUsageFiltered(ctx,
		store.CustomerFilter{Query: "RAVI-" + suffix})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(usage); !got[ravi.ID] || got[meena.ID] {
		t.Fatalf("email khoj galat: %v", got)
	}
	// "%" aam akshar hai, wildcard nahi: sirf Ravi milega.
	usage, err = db.ListCustomersUsageFiltered(ctx,
		store.CustomerFilter{Query: "%"})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(usage); !got[ravi.ID] || got[meena.ID] {
		t.Fatalf("%% wildcard ban gaya: %v", got)
	}
	// Plan filter.
	usage, err = db.ListCustomersUsageFiltered(ctx,
		store.CustomerFilter{Query: suffix, Plan: "growth"})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(usage); got[ravi.ID] || !got[meena.ID] {
		t.Fatalf("plan filter galat: %v", got)
	}

	// Audit filter: q + action + actor teeno ek saath (AND),
	// total filter ke baad ki ginati.
	action := "test.search." + suffix
	actor := "tester-" + suffix
	if err := db.InsertAudit(ctx, actor, action, "target-1", "pehla record"); err != nil {
		t.Fatal(err)
	}
	if err := db.InsertAudit(ctx, actor, action, "target-2", "doosra record"); err != nil {
		t.Fatal(err)
	}
	if err := db.InsertAudit(ctx, "koi-aur-"+suffix, action, "target-3", "pehla record"); err != nil {
		t.Fatal(err)
	}

	entries, total, err := db.ListAuditFiltered(ctx, store.AuditFilter{
		Query: "PEHLA", Action: action, Actor: actor, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(entries) != 1 || entries[0].Target != "target-1" {
		t.Fatalf("audit AND filter galat: total=%d entries=%+v", total, entries)
	}
	// Sirf action: teeno record.
	_, total, err = db.ListAuditFiltered(ctx, store.AuditFilter{
		Action: action, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Fatalf("audit action filter total=%d, 3 chahiye tha", total)
	}
	// q detail ke alawa target me bhi khojta hai.
	entries, total, err = db.ListAuditFiltered(ctx, store.AuditFilter{
		Query: "target-2", Action: action, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(entries) != 1 {
		t.Fatalf("audit target khoj galat: total=%d", total)
	}
	// Purana ListAudit bina filter ke bhi chale.
	if _, _, err := db.ListAudit(ctx, 5, 0); err != nil {
		t.Fatalf("ListAudit fail: %v", err)
	}
}
