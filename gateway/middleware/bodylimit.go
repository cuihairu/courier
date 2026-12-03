package middleware

import "net/http"

// MaxBodyBytes is the uniform request body cap (1MiB; audit 2026-10-18 table 1 item #2: public JSON endpoints
// without a size cap = an arbitrarily large body exhausting memory). The largest legal payload in the contract is the
// open-set support ticket context; 1MiB is sufficient and caps per-request memory.
// Overruns surface as *http.MaxBytesError on read, turned into 400 by each decode site, after which the connection is dropped.
const MaxBodyBytes int64 = 1 << 20

// MaxBody is the request body size cap: wraps the body in http.MaxBytesReader and sits at the outermost layer of the chain.
// It takes effect before business decoding; bodyless requests such as GET pay nothing.
func MaxBody(limit int64) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limit > 0 && r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
			next.ServeHTTP(w, r)
		})
	}
}
