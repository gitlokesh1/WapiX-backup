// Package billing plan aur subscription ke niyam rakhta hai
// (docs/architecture.md, Section 6). Payment gateway abhi nahi hai —
// ye sirf dhancha hai: plan tier, instance seema, subscription sthiti
// aur grace avadhi. Plan badalna admin ke haath me hai.
package billing

import "time"

// Plan ek bechne wala tier hai. InstanceLimit hi seema hai jispar
// naya instance rukta hai.
type Plan struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	InstanceLimit int    `json:"instance_limit"`
}

// Plans saare uplabdh tier hain. Keemat abhi tay nahi hai (Lokesh ka
// faisla), isliye yahan keemat nahi hai — sirf seema hai.
var Plans = []Plan{
	{ID: "starter", Name: "Starter", InstanceLimit: 1},
	{ID: "growth", Name: "Growth", InstanceLimit: 5},
	{ID: "business", Name: "Business", InstanceLimit: 20},
}

// PlanByID tier deta hai; anjaan ID par ok=false.
func PlanByID(id string) (Plan, bool) {
	for _, p := range Plans {
		if p.ID == id {
			return p, true
		}
	}
	return Plan{}, false
}

// Subscription ki sthitiyaan. Stored sthiti admin lagata hai; asal
// (effective) sthiti taarikhon se bhi banti hai — samay khatm ho to
// pehle grace, phir suspended.
const (
	StatusActive    = "active"
	StatusGrace     = "grace"
	StatusSuspended = "suspended"
	StatusCancelled = "cancelled"
)

// GraceDays subscription khatm hone ke baad ki mohlat hai — is dauraan
// maujooda instance chalte rehte hain, naya instance nahi banta.
const GraceDays = 7

// Subscription ek customer ki subscription ka haal hai.
type Subscription struct {
	StoredStatus string     // DB me darj sthiti (admin ki lagayi hui)
	EndsAt       *time.Time // subscription kab khatm hoti hai; nil = koi taarikh nahi
	// GraceEndsAt purana DB column hai — ab ispar bharosa NAHI hota.
	// Grace hamesha EndsAt + GraceDays se banti hai, taaki nayi
	// ends-date lagne par purani grace-date peeche na reh jaye aur
	// customer galat samay par band/chalu na ho. Field sirf isliye
	// hai ki caller DB ki value bhej sake; GraceEnd use nahi padhta.
	GraceEndsAt *time.Time
}

// EffectiveStatus aaj ki asal sthiti deta hai.
//   - admin ne suspended/cancelled lagaya ho to wahi chalega;
//   - EndsAt na ho ya abhi baaki ho to active;
//   - EndsAt beet gayi par grace baaki ho to grace;
//   - grace bhi beet gayi to suspended.
func (s Subscription) EffectiveStatus(now time.Time) string {
	if s.StoredStatus == StatusSuspended || s.StoredStatus == StatusCancelled {
		return s.StoredStatus
	}
	if s.EndsAt == nil || !now.After(*s.EndsAt) {
		return StatusActive
	}
	if !now.After(s.GraceEnd()) {
		return StatusGrace
	}
	return StatusSuspended
}

// GraceEnd grace khatm hone ka samay deta hai — hamesha
// EndsAt + GraceDays, stored GraceEndsAt chahe kuch bhi ho.
// EndsAt hi na ho to grace bhi nahi hai (zero time).
func (s Subscription) GraceEnd() time.Time {
	if s.EndsAt != nil {
		return s.EndsAt.AddDate(0, 0, GraceDays)
	}
	return time.Time{}
}

// ValidGraceWindow jaanchta hai ki haath se di gayi grace-date
// seema ke andar hai ya nahi: grace ends-date ke baad shuru hokar
// EndsAt + GraceDays se aage kabhi nahi ja sakti. Admin parat
// grace_ends_at lete samay ye jaanch lagaye; billing parat khud
// stored grace-date ko maanti hi nahi (GraceEnd dekho), ye sirf
// galat taarikh DB me jaane se rokne ke liye hai.
// Dono me se koi nil ho to jaanchne ko kuch nahi — sahi maano.
func ValidGraceWindow(endsAt, graceEndsAt *time.Time) bool {
	if endsAt == nil || graceEndsAt == nil {
		return true
	}
	return graceEndsAt.After(*endsAt) &&
		!graceEndsAt.After(endsAt.AddDate(0, 0, GraceDays))
}

// Machine-code: server ke billing sandesh ke shuru me "[code] "
// bankar aate hain, taaki dashboard code pehchankar sandesh apni
// bhasha me dikha sake (web/src/i18n.tsx ke err.* key). Code kabhi
// badlo mat — dashboard inhi par bandha hai.
const (
	CodeInstanceLimit         = "instance_limit_reached"
	CodeSubscriptionGrace     = "subscription_grace"
	CodeSubscriptionSuspended = "subscription_suspended"
	CodeSubscriptionCancelled = "subscription_cancelled"
)

// denial karan ko machine-code ke saath bandhta hai.
func denial(code, message string) string {
	return "[" + code + "] " + message
}

// CodeOf karan ke shuru wala machine-code deta hai; code na ho to "".
func CodeOf(reason string) string {
	if len(reason) < 3 || reason[0] != '[' {
		return ""
	}
	for i := 1; i < len(reason); i++ {
		if reason[i] == ']' {
			return reason[1:i]
		}
	}
	return ""
}

// CanCreateInstance batata hai ki naya instance ban sakta hai ya nahi,
// aur nahi to kyun. Grace me maujooda chalta hai, naya nahi banta —
// taaki customer ko samay mile par seema ka matlab bhi bane rahe.
func CanCreateInstance(status string, used, limit int) (bool, string) {
	switch status {
	case StatusSuspended:
		return false, denial(CodeSubscriptionSuspended,
			"subscription band hai (suspended) — naya instance nahi ban sakta, pehle subscription chaalu karein")
	case StatusCancelled:
		return false, denial(CodeSubscriptionCancelled,
			"subscription radd hai (cancelled) — naya instance nahi ban sakta")
	case StatusGrace:
		return false, denial(CodeSubscriptionGrace,
			"subscription ki mohlat (grace) chal rahi hai — maujooda instance chalenge, naya instance subscription badhane ke baad banega")
	}
	// Seema 0 (ya usse kam) ka matlab band hai, aseemit nahi —
	// galti se 0 lag jaye to customer bina seema ke na ban jaye.
	if limit <= 0 {
		return false, denial(CodeInstanceLimit,
			"plan ki instance seema 0 hai — naya instance band hai")
	}
	if used >= limit {
		return false, denial(CodeInstanceLimit,
			"plan ki instance seema poori ho gayi hai")
	}
	return true, ""
}

// CanSendMessage batata hai ki message bhejna chaalu hai ya nahi.
// Grace me bhejna chalta hai; suspended/cancelled me rukta hai.
func CanSendMessage(status string) (bool, string) {
	switch status {
	case StatusSuspended:
		return false, denial(CodeSubscriptionSuspended,
			"subscription band hai (suspended) — message nahi bheja ja sakta")
	case StatusCancelled:
		return false, denial(CodeSubscriptionCancelled,
			"subscription radd hai (cancelled) — message nahi bheja ja sakta")
	}
	return true, ""
}

// CanUseService batata hai ki service wale kaam (link, checkpoint,
// API key banana, webhook, group, number jaanch) chaalu hain ya
// nahi. Grace me sab chalta hai; suspended/cancelled me rukta hai.
// Padhna (GET) aur saaf-safai (delete/revoke/logout) isse band
// nahi hote — wo caller tay karta hai.
func CanUseService(status string) (bool, string) {
	switch status {
	case StatusSuspended:
		return false, denial(CodeSubscriptionSuspended,
			"subscription band hai (suspended) — ye kaam nahi ho sakta, pehle subscription chaalu karein")
	case StatusCancelled:
		return false, denial(CodeSubscriptionCancelled,
			"subscription radd hai (cancelled) — ye kaam nahi ho sakta")
	}
	return true, ""
}

// ValidStoredStatus jaanchta hai ki admin jo sthiti laga raha hai wo
// sahi naam hai ya nahi. Grace taarikh se banti hai, haath se nahi lagti.
func ValidStoredStatus(s string) bool {
	return s == StatusActive || s == StatusSuspended || s == StatusCancelled
}
