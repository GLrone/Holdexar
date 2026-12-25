//go:build !windows

package systemx

import (
	"context"
	"net/http"
)

func registerPosterDownloads(*http.ServeMux, func(context.Context) string) {}
