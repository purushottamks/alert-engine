package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"alertengine/app/engine/service"
)

type accept struct{}

func (accept) Apply(context.Context, []service.Tick) error { return nil }

func TestAuthorization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		configured, header string
		want               int
	}{
		{"secret", "Bearer secret", http.StatusOK},
		{"secret", "Bearer other", http.StatusUnauthorized},
		{"secret", "", http.StatusUnauthorized},
		{"", "Bearer ", http.StatusUnauthorized},
		{"", "Bearer x", http.StatusUnauthorized},
		{AnyToken, "Bearer whatever", http.StatusOK},
		{AnyToken, "Bearer ", http.StatusUnauthorized},
		{AnyToken, "", http.StatusUnauthorized},
	} {
		router := gin.New()
		New(accept{}, tc.configured).Register(router)
		request := httptest.NewRequest(http.MethodPost, "/eval/ticks", strings.NewReader(`{"ticks":[]}`))
		if tc.header != "" {
			request.Header.Set("Authorization", tc.header)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != tc.want {
			t.Errorf("token %q, header %q: got %d, want %d", tc.configured, tc.header, response.Code, tc.want)
		}
	}
}
