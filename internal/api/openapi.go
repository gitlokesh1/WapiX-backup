package api

import (
	_ "embed"
	"net/http"
)

// OpenAPI spec — customer API ka ekmatra sach. Dashboard ka
// /docs page (Swagger wale andaaz me) yahi spec padhkar banta
// hai, isliye docs aur spec kabhi alag nahi hote. Spec me sirf
// customer raaste hain; admin ka koi ullekh nahi hai.
//
//go:embed openapi.json
var openAPISpec []byte

// openAPI: GET /api/v1/openapi.json — bina login khula hai, taaki
// customer kharidne se pehle bhi API dekh sake.
func openAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(openAPISpec)
}
