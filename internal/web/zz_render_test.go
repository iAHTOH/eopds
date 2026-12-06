package web

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"
)

func TestRenderScanSection(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	_ = st.SetSetting(ctx, scanPathsKey, `["/srv/e-Book/"]`, 0)
	_ = st.SetSetting(ctx, scanUseINPXKey, "1", 0)

	_, sess, csrfC := adminSession(t, srv)
	r := httptest.NewRequest("GET", "/settings?sec=scan", nil)
	r.AddCookie(sess)
	r.AddCookie(csrfC)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, r)
	if rec.Code != 200 {
		t.Fatalf("code=%d", rec.Code)
	}
	var buf bytes.Buffer
	buf.Write(rec.Body.Bytes())
	s := buf.String()
	i := bytes.Index([]byte(s), []byte(`action="/settings/scan-dirs"`))
	if i > 0 {
		t.Logf("FORM START:\n%s", s[i-300:i+2600])
	}
	j := bytes.Index([]byte(s), []byte("use_inpx"))
	t.Logf("use_inpx idx=%d", j)
}
