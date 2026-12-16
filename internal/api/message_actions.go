package api

// Customer message actions:
//   POST /api/v1/messages/{id}/cancel — kataar wala message radd
//   POST /api/v1/messages/{id}/retry  — failed/cancelled dobara kataar me
//
// Raaste coordinator bandhega. Malik jaanch getMessage wali hi
// hai: message customer ke apne instance ka hona chahiye,
// instance-scoped key sirf apne instance ka — doosra ho to 404,
// taaki doosre ke message ka pata hi na chale. Scoped key par ye
// kaam band nahi hai (message bhejna/dekhna scoped key ka hi kaam
// hai, naam/disconnect jaisa malik-kaam nahi).
//
// Asal status badlav store ke ek-statement UPDATE me hota hai
// (status ki shart WHERE me), isliye claim ke saath race nahi
// hoti; yahan pehle padhi status sirf malik jaanch ke liye hai,
// faisla UPDATE hi karta hai.

import (
	"context"
	"errors"
	"log"
	"net/http"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// messageAction ek kaam (cancel/retry) ka pakka roop hai: safal
// status, takraav par machine code + sandesh, aur kaun si purani
// status par kaam chalega (store ke guard se bandha).
type messageAction struct {
	doneStatus string
	code       string
	conflict   string
	failed     string
	allowed    func(status string) bool
}

var (
	cancelAction = messageAction{
		doneStatus: "cancelled",
		code:       "message_not_cancellable",
		conflict:   "message ab kataar me nahi hai — sirf kataar wala message cancel ho sakta hai",
		failed:     "message cancel nahi ho paya",
		allowed:    store.CanCancelMessage,
	}
	retryAction = messageAction{
		doneStatus: "queued",
		code:       "message_not_retryable",
		conflict:   "sirf failed ya cancelled message dobara kataar me ja sakta hai",
		failed:     "message dobara kataar me nahi ja paya",
		allowed:    store.CanRetryMessage,
	}
)

// ownedMessage raaste wala message laata hai aur malik jaanchta
// hai (getMessage wala pattern). Na mile, galat UUID ho, doosre
// customer ka ho, ya scoped key ke doosre instance ka ho — sab
// me 404. Theek ho to message aur true.
func (s *server) ownedMessage(w http.ResponseWriter, r *http.Request) (*store.Message, bool) {
	auth := authFrom(r.Context())
	msg, err := s.deps.DB.GetMessage(r.Context(), r.PathValue("id"))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Printf("api: message padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "message nahi mil paya")
		return nil, false
	}
	if err != nil || msg == nil {
		writeError(w, http.StatusNotFound, "message nahi mila")
		return nil, false
	}
	// Malik jaanch message ke instance se hoti hai.
	if auth.instanceID != "" && auth.instanceID != msg.InstanceID {
		writeError(w, http.StatusNotFound, "message nahi mila")
		return nil, false
	}
	inst, err := s.deps.DB.GetInstance(r.Context(), msg.InstanceID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Printf("api: message ke instance padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "message nahi mil paya")
		return nil, false
	}
	if err != nil || inst == nil || inst.CustomerID != auth.customerID {
		writeError(w, http.StatusNotFound, "message nahi mila")
		return nil, false
	}
	return msg, true
}

// cancelCustomerMessage: POST /api/v1/messages/{id}/cancel
// Sirf 'queued' message cancel hoga; warna 409
// message_not_cancellable.
func (s *server) cancelCustomerMessage(w http.ResponseWriter, r *http.Request) {
	s.customerMessageAction(w, r, cancelAction,
		s.deps.DB.CancelQueuedMessage)
}

// retryCustomerMessage: POST /api/v1/messages/{id}/retry
// Sirf 'failed'/'cancelled' message dobara kataar me jayega;
// warna 409 message_not_retryable.
func (s *server) retryCustomerMessage(w http.ResponseWriter, r *http.Request) {
	s.customerMessageAction(w, r, retryAction,
		s.deps.DB.RetryFailedMessage)
}

// customerMessageAction cancel/retry ka saajha raasta hai: malik
// jaanch, store ka ek-statement badlav, na ho to maujooda status
// padhkar 409/404 ka faisla.
func (s *server) customerMessageAction(w http.ResponseWriter, r *http.Request,
	action messageAction,
	apply func(ctx context.Context, id string) (bool, error)) {
	msg, ok := s.ownedMessage(w, r)
	if !ok {
		return
	}
	done, err := apply(r.Context(), msg.ID)
	if err != nil {
		log.Printf("api: message %s fail (%s): %v", action.doneStatus, msg.ID, err)
		writeError(w, http.StatusInternalServerError, action.failed)
		return
	}
	if !done {
		// Status beech me badal gayi (jaise claim jeet gaya) ya
		// message hat gaya. Maujooda sthiti padhkar tay karo:
		// gaya ho to 404, warna takraav 409 pakke code ke saath.
		fresh, err := s.deps.DB.GetMessage(r.Context(), msg.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			log.Printf("api: message dobara padhna fail: %v", err)
			writeError(w, http.StatusInternalServerError, "message nahi mil paya")
			return
		}
		if err != nil || fresh == nil {
			writeError(w, http.StatusNotFound, "message nahi mila")
			return
		}
		writeErrorCode(w, http.StatusConflict, action.code, action.conflict)
		return
	}
	// Kataar badli hai: retry wala abhi uth sakta hai, aur cancel
	// se ruka head hatne par peeche wala aage badh sakta hai —
	// worker ko jaga do (enqueue wala hi pattern).
	if s.deps.Queue != nil {
		s.deps.Queue.Wake()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":     msg.ID,
		"status": action.doneStatus,
	})
}
