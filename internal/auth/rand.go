package auth

import "crypto/rand"

// cryptoRandRead is a thin indirection so tests can stub randomness if needed.
var cryptoRandRead = rand.Read
