package store

// Customer message actions: kataar wala message cancel,
// failed/cancelled message dobara kataar me (retry).
//
// Dono badlav ek hi UPDATE statement me hote hain jisme purani
// status ki shart WHERE me hai — queue worker ke claim ke saath
// race ho hi nahi sakti: ya to claim pehle jeetega (message
// 'sending', cancel nahi hoga) ya cancel pehle (message
// 'cancelled', claim use uthayega hi nahi kyunki claim sirf
// 'queued' uthata hai). Chat mirror (chat_messages) ka status bhi
// usi statement ke CTE me saath badalta hai, MarkMessageSent wala
// hi pattern.
//
// Dhyaan: 'cancelled' status ke liye messages aur chat_messages
// dono ke status CHECK me 'cancelled' jodna hoga (migration
// coordinator lagayega) — bina uske ye UPDATE CHECK par rukega.

import (
	"context"
	"fmt"
)

// CanCancelMessage batata hai ki is status wala message cancel ho
// sakta hai ya nahi: sirf kataar me pada ('queued') message.
// 'sending' wala bheja ja raha hai — use beech me rokna surakshit
// nahi; 'sent'/'failed'/'cancelled' par cancel ka matlab nahi.
func CanCancelMessage(status string) bool {
	return status == "queued"
}

// CanRetryMessage batata hai ki is status wala message dobara
// kataar me ja sakta hai ya nahi: sirf 'failed' ya 'cancelled'.
// 'queued'/'sending' pehle se kataar me hain, 'sent' ja chuka hai.
func CanRetryMessage(status string) bool {
	return status == "failed" || status == "cancelled"
}

// CancelQueuedMessage kataar wale message ko 'cancelled' karta
// hai aur chat mirror ko bhi. Badlav hua to (true, nil); message
// kataar me na ho (status badal chuki ho), na mile, ya ID galat
// UUID ho to (false, nil) — caller maujooda status padhkar
// 409/404 tay karega. Asli DB gadbad par error.
func (d *DB) CancelQueuedMessage(ctx context.Context, id string) (bool, error) {
	if !isUUID(id) {
		return false, nil
	}
	// Ginati QueryRow se aati hai — CTE ke aakhir me SELECT ho to
	// Exec ka RowsAffected hamesha 1 deta hai, asal ginati nahi
	// (MarkMessageSent wali hi baat).
	var n int64
	err := d.pool.QueryRow(ctx, `
		WITH marked AS (
			UPDATE messages
			SET status = 'cancelled',
				claimed_at = NULL, next_attempt_at = NULL
			WHERE id = $1 AND status = 'queued'
			RETURNING id
		), mirror AS (
			UPDATE chat_messages SET status = 'cancelled'
			WHERE queue_message_id IN (SELECT id FROM marked)
		)
		SELECT count(*) FROM marked`, id).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("store: message cancel nahi hua: %w", err)
	}
	return n > 0, nil
}

// RetryFailedMessage 'failed' ya 'cancelled' message ko dobara
// kataar me daalta hai: attempts shuru se (0), agli koshish abhi
// (next_attempt_at = now()), purana fail karan aur lease saaf.
// Chat mirror 'queued' ho jata hai. Kram: message ka purana seq
// bana rehta hai, isliye wo naye kataar wale messageon se pehle
// uthega — sabse purana pehle, kataar ka aam niyam.
//
// Badlav hua to (true, nil); status 'failed'/'cancelled' na ho,
// message na mile, ya ID galat UUID ho to (false, nil).
func (d *DB) RetryFailedMessage(ctx context.Context, id string) (bool, error) {
	if !isUUID(id) {
		return false, nil
	}
	var n int64
	err := d.pool.QueryRow(ctx, `
		WITH marked AS (
			UPDATE messages
			SET status = 'queued', attempts = 0,
				next_attempt_at = now(), fail_reason = NULL,
				claimed_at = NULL
			WHERE id = $1 AND status IN ('failed', 'cancelled')
			RETURNING id
		), mirror AS (
			UPDATE chat_messages SET status = 'queued'
			WHERE queue_message_id IN (SELECT id FROM marked)
		)
		SELECT count(*) FROM marked`, id).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("store: message dobara kataar me nahi gaya: %w", err)
	}
	return n > 0, nil
}
