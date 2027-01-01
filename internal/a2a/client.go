package a2a

import "net/http"

// NoRedirect is the client for other hubs: it follows no redirect, so no host is called that was not checked.
var NoRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
