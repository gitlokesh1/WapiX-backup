package api

// Admin access control — kisi
// customer ki API key aur login session admin panel se dekhna aur
// band karna (ek-ek karke ya saare ek saath). Account kabze ya
// key leak ki haalat me admin ko customer ke password reset ka
// intezaar nahi karna padega.
//
// Saare raaste requireAdmin ke peeche hain. Jawab me key ka hash/
// prefix ya session token ka hash kabhi nahi jaata. Har band
// karna audit log me jaata hai. Admin ka apna session inse kabhi
// band nahi hota — store kind='customer' + customer_id par
// bandha hai (store/admin_access.go dekhein).

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// samayYaNull samay ko RFC3339 string me, nil ho to null deta hai.
func samayYaNull(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

// --- Customer ki API key ---

// adminListCustomerAPIKeys: GET /api/v1/admin/customers/{id}/api-keys
// Customer na ho to 404. Jawab {"keys":[...]} — hash/secret nahi.
func (s *server) adminListCustomerAPIKeys(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	keys, err := s.deps.DB.ListCustomerAPIKeys(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "customer nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: admin customer API key suchi fail: %v", err)
		writeError(w, http.StatusInternalServerError, "api key suchi nahi mil payi")
		return
	}
	out := make([]map[string]any, 0, len(keys))
	for i := range keys {
		k := &keys[i]
		row := map[string]any{
			"id":           k.ID,
			"name":         k.Name,
			"instance_id":  nil,
			"created_at":   k.CreatedAt.UTC().Format(time.RFC3339),
			"last_used_at": samayYaNull(k.LastUsedAt),
			"revoked_at":   samayYaNull(k.RevokedAt),
		}
		if k.InstanceID != nil {
			row["instance_id"] = *k.InstanceID
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": out})
}

// adminRevokeCustomerAPIKey:
// DELETE /api/v1/admin/customers/{id}/api-keys/{keyId}
// Key doosre customer ki ho ya ho hi na to 404; pehle se band ho
// to bhi safal (idempotent).
func (s *server) adminRevokeCustomerAPIKey(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, keyID := r.PathValue("id"), r.PathValue("keyId")
	alreadyRevoked, err := s.deps.DB.RevokeCustomerAPIKey(r.Context(), id, keyID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "api key nahi mili")
		return
	}
	if err != nil {
		log.Printf("api: admin API key band karna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "api key band nahi ho payi")
		return
	}
	s.audit(r, "customer.api_key_revoke", id,
		fmt.Sprintf("key_id=%s already_revoked=%v", keyID, alreadyRevoked))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// adminRevokeAllCustomerAPIKeys:
// POST /api/v1/admin/customers/{id}/api-keys/revoke-all
// Jawab {"revoked": n} — is baar band hui key ki ginati.
func (s *server) adminRevokeAllCustomerAPIKeys(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	revoked, err := s.deps.DB.RevokeAllCustomerAPIKeys(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "customer nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: admin saari API key band karna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "api key band nahi ho payi")
		return
	}
	s.audit(r, "customer.api_keys_revoke_all", id,
		fmt.Sprintf("revoked=%d", revoked))
	writeJSON(w, http.StatusOK, map[string]any{"revoked": revoked})
}

// --- Customer ke login session ---

// adminListCustomerSessions: GET /api/v1/admin/customers/{id}/sessions
// Chalu session pehle, zyada se zyada 50. Token hash kabhi nahi;
// read_only=true wala admin ka view-as session hai. Customer na
// ho to 404.
func (s *server) adminListCustomerSessions(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	sessions, err := s.deps.DB.ListCustomerSessions(r.Context(), r.PathValue("id"), 50)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "customer nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: admin customer session suchi fail: %v", err)
		writeError(w, http.StatusInternalServerError, "session suchi nahi mil payi")
		return
	}
	out := make([]map[string]any, 0, len(sessions))
	for i := range sessions {
		sess := &sessions[i]
		out = append(out, map[string]any{
			"id":         sess.ID,
			"created_at": sess.CreatedAt.UTC().Format(time.RFC3339),
			"expires_at": sess.ExpiresAt.UTC().Format(time.RFC3339),
			"revoked_at": samayYaNull(sess.RevokedAt),
			"read_only":  sess.ReadOnly,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

// adminRevokeCustomerSession:
// DELETE /api/v1/admin/customers/{id}/sessions/{sessionId}
// Session doosre customer ka ho ya ho hi na to 404; pehle se band
// ho to bhi safal (idempotent).
func (s *server) adminRevokeCustomerSession(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, sessionID := r.PathValue("id"), r.PathValue("sessionId")
	alreadyRevoked, err := s.deps.DB.RevokeCustomerSession(r.Context(), id, sessionID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "session nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: admin session band karna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "session band nahi ho paya")
		return
	}
	s.audit(r, "customer.session_revoke", id,
		fmt.Sprintf("session_id=%s already_revoked=%v", sessionID, alreadyRevoked))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// adminRevokeAllCustomerSessions:
// POST /api/v1/admin/customers/{id}/sessions/revoke-all
// Jawab {"revoked": n} — is baar band hue chalu session ki ginati
// (view-as samet; admin ka apna session kabhi nahi).
func (s *server) adminRevokeAllCustomerSessions(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	revoked, err := s.deps.DB.RevokeAllCustomerSessions(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "customer nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: admin saare session band karna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "session band nahi ho paya")
		return
	}
	s.audit(r, "customer.sessions_revoke_all", id,
		fmt.Sprintf("revoked=%d", revoked))
	writeJSON(w, http.StatusOK, map[string]any{"revoked": revoked})
}
