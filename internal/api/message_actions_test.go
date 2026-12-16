package api

// Message cancel/retry handler tests: kaam ka roop aur
// galat UUID wali rok bina DB, poora contract asal PostgreSQL par
// (WAPIX_TEST_DATABASE_URL set ho tabhi). Route coordinator
// bandhega, isliye handler seedhe auth context ke saath bulaye
// jaate hain (customer_views_test wala hi pattern).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// Har kaam ka pakka roop: safal status, takraav code, aur guard
// store wale niyam se bandha hai.
func TestMessageActionRoop(t *testing.T) {
	if cancelAction.doneStatus != "cancelled" ||
		cancelAction.code != "message_not_cancellable" {
		t.Fatalf("cancel ka roop galat: %+v", cancelAction)
	}
	if retryAction.doneStatus != "queued" ||
		retryAction.code != "message_not_retryable" {
		t.Fatalf("retry ka roop galat: %+v", retryAction)
	}
	for _, status := range []string{"queued", "sending", "sent", "failed", "cancelled"} {
		if cancelAction.allowed(status) != store.CanCancelMessage(status) {
			t.Errorf("cancel guard %q par store se alag hai", status)
		}
		if retryAction.allowed(status) != store.CanRetryMessage(status) {
			t.Errorf("retry guard %q par store se alag hai", status)
		}
	}
}

// Galat UUID par DB chhune se pehle 404 — nil DB par bhi panic
// nahi hona chahiye (store ka isUUID guard).
func TestMessageActionInvalidUUIDWithoutDB(t *testing.T) {
	s := &server{}
	for _, handler := range []func(http.ResponseWriter, *http.Request){
		s.cancelCustomerMessage, s.retryCustomerMessage,
	} {
		for _, id := range []string{"kuch-bhi", "123", ""} {
			req := httptest.NewRequest("POST", "/api/v1/messages/"+id+"/cancel", nil)
			req.SetPathValue("id", id)
			req = req.WithContext(context.WithValue(req.Context(), ctxKey{},
				authInfo{customerID: "c1"}))
			rec := httptest.NewRecorder()
			handler(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("galat UUID %q par 404 chahiye tha, mila %d — %s",
					id, rec.Code, rec.Body.String())
			}
		}
	}
}

func TestMessageCancelRetryIntegration(t *testing.T) {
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
	custA, err := db.CreateCustomer(ctx, "Action A "+suffix, "growth", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, custA.ID)
	custB, err := db.CreateCustomer(ctx, "Action B "+suffix, "starter", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, custB.ID)
	instA1, err := db.CreateInstance(ctx, custA.ID, "Dukaan "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	instA2, err := db.CreateInstance(ctx, custA.ID, "Doosra "+suffix)
	if err != nil {
		t.Fatal(err)
	}

	s := &server{deps: Deps{DB: db}}
	call := func(handler func(http.ResponseWriter, *http.Request),
		id string, auth authInfo) (int, map[string]any, string) {
		req := httptest.NewRequest("POST", "/api/v1/messages/"+id+"/cancel",
			strings.NewReader(""))
		req.SetPathValue("id", id)
		req = req.WithContext(context.WithValue(req.Context(), ctxKey{}, auth))
		rec := httptest.NewRecorder()
		handler(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}
	must := func(what string, got, want int, raw string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: status %d, chahiye %d — %s", what, got, want, raw)
		}
	}
	ownerA := authInfo{customerID: custA.ID}
	ownerB := authInfo{customerID: custB.ID}
	scopedA1 := authInfo{customerID: custA.ID, instanceID: instA1.ID}
	scopedA2 := authInfo{customerID: custA.ID, instanceID: instA2.ID}

	msg, err := db.EnqueueMessage(ctx, instA1.ID, "919999999999", "cancel wala "+suffix)
	if err != nil {
		t.Fatal(err)
	}

	// Doosra customer aur scoped key ka doosra instance: 404,
	// message kataar me hi rahe (leak bhi nahi, badlav bhi nahi).
	code, _, raw := call(s.cancelCustomerMessage, msg.ID, ownerB)
	must("doosre customer ka cancel", code, http.StatusNotFound, raw)
	code, _, raw = call(s.cancelCustomerMessage, msg.ID, scopedA2)
	must("scoped doosre instance ka cancel", code, http.StatusNotFound, raw)
	code, _, raw = call(s.retryCustomerMessage, msg.ID, ownerB)
	must("doosre customer ka retry", code, http.StatusNotFound, raw)
	if fresh, err := db.GetMessage(ctx, msg.ID); err != nil || fresh.Status != "queued" {
		t.Fatalf("rok ke baad message queued rehna chahiye tha: %+v err=%v", fresh, err)
	}

	// Queued par retry: 409 pakke code ke saath.
	code, out, raw := call(s.retryCustomerMessage, msg.ID, ownerA)
	must("queued retry", code, http.StatusConflict, raw)
	if out["code"] != "message_not_retryable" {
		t.Fatalf("queued retry code galat: %s", raw)
	}

	// Malik cancel: 200 {id, status:cancelled}.
	code, out, raw = call(s.cancelCustomerMessage, msg.ID, ownerA)
	must("malik cancel", code, http.StatusOK, raw)
	if out["id"] != msg.ID || out["status"] != "cancelled" {
		t.Fatalf("cancel jawab galat: %s", raw)
	}
	// Cancelled par dobara cancel: 409 message_not_cancellable.
	code, out, raw = call(s.cancelCustomerMessage, msg.ID, ownerA)
	must("dobara cancel", code, http.StatusConflict, raw)
	if out["code"] != "message_not_cancellable" {
		t.Fatalf("dobara cancel code galat: %s", raw)
	}

	// Scoped key apne instance ka retry kar sakti hai: 200 queued.
	code, out, raw = call(s.retryCustomerMessage, msg.ID, scopedA1)
	must("scoped apna retry", code, http.StatusOK, raw)
	if out["id"] != msg.ID || out["status"] != "queued" {
		t.Fatalf("retry jawab galat: %s", raw)
	}

	// Sent par cancel/retry dono 409.
	claimed, err := db.ClaimNextMessage(ctx, instA1.ID)
	if err != nil || claimed == nil || claimed.ID != msg.ID {
		t.Fatalf("message uthna chahiye tha: %+v err=%v", claimed, err)
	}
	code, out, raw = call(s.cancelCustomerMessage, msg.ID, ownerA)
	must("sending cancel", code, http.StatusConflict, raw)
	if out["code"] != "message_not_cancellable" {
		t.Fatalf("sending cancel code galat: %s", raw)
	}
	if err := db.MarkMessageSent(ctx, msg.ID, "wamid-test-"+suffix); err != nil {
		t.Fatal(err)
	}
	code, _, raw = call(s.cancelCustomerMessage, msg.ID, ownerA)
	must("sent cancel", code, http.StatusConflict, raw)
	code, out, raw = call(s.retryCustomerMessage, msg.ID, ownerA)
	must("sent retry", code, http.StatusConflict, raw)
	if out["code"] != "message_not_retryable" {
		t.Fatalf("sent retry code galat: %s", raw)
	}

	// Na-mila sahi UUID: 404.
	code, _, raw = call(s.cancelCustomerMessage,
		"00000000-0000-0000-0000-000000000000", ownerA)
	must("na-mila message cancel", code, http.StatusNotFound, raw)
}
