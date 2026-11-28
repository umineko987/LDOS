package discovery

import (
	"ldos/backend/internal/scheduler"
)

type Request struct {
	Site, URL                                          string
	Keyword                                            *string
	Limit                                              int
	RangeKind                                          string
	Policy                                             scheduler.Policy
	ProxyMode, CredentialsRef, CookiesFile, ConfigFile string
	ExtraArgs                                          []string
	TimeoutSeconds                                     float64
	timeline                                           bool
}

type GalleryAdapter struct{ Transport *Transport }
