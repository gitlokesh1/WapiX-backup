package session

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gitlokesh1/WapiX/internal/billing"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// Seema 0 = band hai, aseemit nahi.
func TestCreateInstanceLimitZeroIsClosed(t *testing.T) {
	m, fs := managerWith(&store.Customer{
		ID: "c1", Plan: "starter", InstanceLimit: 0, SubscriptionStatus: "active",
	}, 0)
	_, err := m.CreateInstance(context.Background(), "c1", "Pehla")
	if !errors.Is(err, ErrInstanceLimit) || fs.created != 0 {
		t.Fatalf("seema 0 par ErrInstanceLimit chahiye tha, mila: %v", err)
	}
}

// Manaahi ka sandesh dohra nahi hona chahiye aur uske shuru me
// machine-code hona chahiye, taaki dashboard apni bhasha me
// dikha sake.
func TestCreateInstanceDenialMessageHasCodeOnce(t *testing.T) {
	m, _ := managerWith(&store.Customer{
		ID: "c1", Plan: "starter", InstanceLimit: 1, SubscriptionStatus: "active",
	}, 1)
	_, err := m.CreateInstance(context.Background(), "c1", "Doosra")
	if err == nil {
		t.Fatal("seema par error chahiye tha")
	}
	if got := billing.CodeOf(err.Error()); got != billing.CodeInstanceLimit {
		t.Fatalf("sandesh me machine-code nahi: %q", err.Error())
	}
	if strings.Count(err.Error(), "seema poori") != 1 {
		t.Fatalf("sandesh dohra hai: %q", err.Error())
	}

	m, _ = managerWith(&store.Customer{
		ID: "c1", Plan: "business", InstanceLimit: 20, SubscriptionStatus: "cancelled",
	}, 0)
	_, err = m.CreateInstance(context.Background(), "c1", "Naya")
	if !errors.Is(err, ErrSubscription) ||
		billing.CodeOf(err.Error()) != billing.CodeSubscriptionCancelled {
		t.Fatalf("cancelled par code wala ErrSubscription chahiye tha, mila: %v", err)
	}
}

// Custom seema plan se badi ho to wahi lagu hoti hai: Business (20)
// customer ko admin ne 50 diya ho to 20 ke baad bhi instance bane,
// 50 par ruk jaye. Custom hatao (nil) to plan wali seema wapas.
func TestCreateInstanceCustomLimit(t *testing.T) {
	custom := 50
	m, fs := managerWith(&store.Customer{
		ID: "c1", Plan: "business", InstanceLimit: 20,
		CustomInstanceLimit: &custom, SubscriptionStatus: "active",
	}, 20)
	if _, err := m.CreateInstance(context.Background(), "c1", "Ikkeesva"); err != nil {
		t.Fatalf("custom seema ke andar instance banna chahiye tha: %v", err)
	}
	if fs.created != 1 {
		t.Fatalf("instance bana nahi, created=%d", fs.created)
	}

	m, fs = managerWith(&store.Customer{
		ID: "c1", Plan: "business", InstanceLimit: 20,
		CustomInstanceLimit: &custom, SubscriptionStatus: "active",
	}, 50)
	_, err := m.CreateInstance(context.Background(), "c1", "Ikyaavanva")
	if !errors.Is(err, ErrInstanceLimit) || fs.created != 0 {
		t.Fatalf("custom seema poori hone par ErrInstanceLimit chahiye tha, mila: %v", err)
	}

	m, fs = managerWith(&store.Customer{
		ID: "c1", Plan: "business", InstanceLimit: 20,
		SubscriptionStatus: "active",
	}, 20)
	_, err = m.CreateInstance(context.Background(), "c1", "Ikkeesva")
	if !errors.Is(err, ErrInstanceLimit) || fs.created != 0 {
		t.Fatalf("custom na ho to plan seema lagni chahiye thi, mila: %v", err)
	}
}
