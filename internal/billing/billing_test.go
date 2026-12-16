package billing

import (
	"testing"
	"time"
)

func TestPlans(t *testing.T) {
	want := map[string]int{"starter": 1, "growth": 5, "business": 20}
	for id, limit := range want {
		p, ok := PlanByID(id)
		if !ok || p.InstanceLimit != limit {
			t.Fatalf("plan %s: mila %+v ok=%v, chahiye limit %d", id, p, ok, limit)
		}
	}
	if _, ok := PlanByID("enterprise"); ok {
		t.Fatal("anjaan plan mil gaya")
	}
}

func TestEffectiveStatus(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	past := now.AddDate(0, 0, -3)  // 3 din pehle khatm, grace chal rahi
	old := now.AddDate(0, 0, -30)  // grace bhi khatm
	future := now.AddDate(0, 1, 0) // abhi baaki
	cases := []struct {
		name string
		sub  Subscription
		want string
	}{
		{"koi taarikh nahi", Subscription{StoredStatus: "active"}, StatusActive},
		{"taarikh baaki", Subscription{StoredStatus: "active", EndsAt: &future}, StatusActive},
		{"grace chal rahi", Subscription{StoredStatus: "active", EndsAt: &past}, StatusGrace},
		{"grace khatm", Subscription{StoredStatus: "active", EndsAt: &old}, StatusSuspended},
		{"admin suspended", Subscription{StoredStatus: "suspended", EndsAt: &future}, StatusSuspended},
		{"admin cancelled", Subscription{StoredStatus: "cancelled"}, StatusCancelled},
	}
	for _, c := range cases {
		if got := c.sub.EffectiveStatus(now); got != c.want {
			t.Errorf("%s: mila %s, chahiye %s", c.name, got, c.want)
		}
	}
	// Stored grace-date par bharosa nahi hota: grace hamesha
	// ends + 7 din hai. Purani (aage ki) grace-date peeche reh
	// gayi ho to bhi sthiti ends-date se hi banegi.
	staleGrace := now.AddDate(0, 0, 2)
	sub := Subscription{StoredStatus: "active", EndsAt: &old, GraceEndsAt: &staleGrace}
	if got := sub.EffectiveStatus(now); got != StatusSuspended {
		t.Errorf("purani grace-date: mila %s, chahiye suspended", got)
	}
	if want := old.AddDate(0, 0, GraceDays); !sub.GraceEnd().Equal(want) {
		t.Errorf("GraceEnd: mila %v, chahiye %v", sub.GraceEnd(), want)
	}
	// Nayi ends-date ke saath purani grace-date peeche ho to bhi
	// grace nayi taarikh se ginni chahiye.
	ends := now.AddDate(0, 0, -3)
	behindGrace := now.AddDate(0, 0, -20)
	sub = Subscription{StoredStatus: "active", EndsAt: &ends, GraceEndsAt: &behindGrace}
	if got := sub.EffectiveStatus(now); got != StatusGrace {
		t.Errorf("nayi ends + purani grace: mila %s, chahiye grace", got)
	}
}

func TestCanCreateInstance(t *testing.T) {
	if ok, _ := CanCreateInstance(StatusActive, 0, 1); !ok {
		t.Fatal("active, seema ke andar — banna chahiye tha")
	}
	if ok, reason := CanCreateInstance(StatusActive, 1, 1); ok || reason == "" {
		t.Fatal("seema poori par rukna chahiye tha, karan ke saath")
	}
	for _, status := range []string{StatusGrace, StatusSuspended, StatusCancelled} {
		if ok, reason := CanCreateInstance(status, 0, 20); ok || reason == "" {
			t.Fatalf("%s me naya instance rukna chahiye tha", status)
		}
	}
	// Seema 0 = band, aseemit nahi.
	for _, limit := range []int{0, -1} {
		ok, reason := CanCreateInstance(StatusActive, 0, limit)
		if ok || CodeOf(reason) != CodeInstanceLimit {
			t.Fatalf("limit %d par band + code chahiye tha, mila ok=%v reason=%q", limit, ok, reason)
		}
	}
	// Har manaahi ke saath machine-code aana chahiye.
	if _, reason := CanCreateInstance(StatusActive, 1, 1); CodeOf(reason) != CodeInstanceLimit {
		t.Fatalf("seema karan me code nahi: %q", reason)
	}
	if _, reason := CanCreateInstance(StatusGrace, 0, 20); CodeOf(reason) != CodeSubscriptionGrace {
		t.Fatalf("grace karan me code nahi: %q", reason)
	}
}

func TestCanSendMessage(t *testing.T) {
	for _, status := range []string{StatusActive, StatusGrace} {
		if ok, _ := CanSendMessage(status); !ok {
			t.Fatalf("%s me message chalna chahiye tha", status)
		}
	}
	wantCode := map[string]string{
		StatusSuspended: CodeSubscriptionSuspended,
		StatusCancelled: CodeSubscriptionCancelled,
	}
	for status, code := range wantCode {
		ok, reason := CanSendMessage(status)
		if ok || CodeOf(reason) != code {
			t.Fatalf("%s me message rukna chahiye tha code ke saath, mila ok=%v reason=%q", status, ok, reason)
		}
	}
	if CodeOf("bina code wala sandesh") != "" || CodeOf("[aadha") != "" {
		t.Fatal("code na ho to CodeOf khaali dena chahiye")
	}
}

func TestValidGraceWindow(t *testing.T) {
	ends := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	within := ends.AddDate(0, 0, 7)
	tooFar := ends.AddDate(0, 0, 8)
	before := ends.AddDate(0, 0, -1)
	if !ValidGraceWindow(&ends, &within) {
		t.Fatal("ends+7 tak ki grace sahi hai")
	}
	if ValidGraceWindow(&ends, &tooFar) || ValidGraceWindow(&ends, &before) ||
		ValidGraceWindow(&ends, &ends) {
		t.Fatal("seema se bahar ki grace-date galat maanni chahiye")
	}
	if !ValidGraceWindow(nil, &tooFar) || !ValidGraceWindow(&ends, nil) {
		t.Fatal("taarikh hi na ho to jaanchne ko kuch nahi")
	}
}

func TestCanUseService(t *testing.T) {
	for _, st := range []string{StatusActive, StatusGrace} {
		if ok, _ := CanUseService(st); !ok {
			t.Fatalf("%s par service chalna chahiye tha", st)
		}
	}
	for _, st := range []string{StatusSuspended, StatusCancelled} {
		ok, reason := CanUseService(st)
		if ok || CodeOf(reason) == "" {
			t.Fatalf("%s par service rukna chahiye tha code ke saath, mila ok=%v reason=%q", st, ok, reason)
		}
	}
}
