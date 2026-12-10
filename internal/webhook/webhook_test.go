package webhook

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type call struct {
	id   int
	full bool
}

func post(t *testing.T, method, secret, body string) (int, []call) {
	t.Helper()
	var calls []call
	h := Handler("s3cret", func(id int, full bool) { calls = append(calls, call{id, full}) })
	req := httptest.NewRequest(method, "/webhook", strings.NewReader(body))
	if secret != "" {
		req.Header.Set("X-Webhook-Secret", secret)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, calls
}

func TestHandlerProductEvent(t *testing.T) {
	code, calls := post(t, http.MethodPost, "s3cret", `{"scope":"store/product/updated","data":{"type":"product","id":7}}`)
	if code != 200 || !reflect.DeepEqual(calls, []call{{7, false}}) {
		t.Fatalf("code=%d calls=%v", code, calls)
	}
}

func TestHandlerInventoryEvent(t *testing.T) {
	code, calls := post(t, http.MethodPost, "s3cret", `{"scope":"store/sku/inventory/updated","data":{"type":"sku","id":55,"inventory":{"product_id":9}}}`)
	if code != 200 || !reflect.DeepEqual(calls, []call{{9, false}}) {
		t.Fatalf("code=%d calls=%v", code, calls)
	}
}

func TestHandlerUnknownEvent(t *testing.T) {
	code, calls := post(t, http.MethodPost, "s3cret", `{"scope":"store/sku/updated","data":{"type":"sku","id":3}}`)
	if code != 200 || !reflect.DeepEqual(calls, []call{{0, true}}) {
		t.Fatalf("code=%d calls=%v", code, calls)
	}
}

func TestHandlerMalformed(t *testing.T) {
	code, calls := post(t, http.MethodPost, "s3cret", `{nope`)
	if code != 200 || !reflect.DeepEqual(calls, []call{{0, true}}) {
		t.Fatalf("code=%d calls=%v", code, calls)
	}
}

func TestHandlerRejects(t *testing.T) {
	big := `{"scope":"` + strings.Repeat("a", 70*1024) + `"}`
	cases := []struct {
		name, method, secret, body string
		want                       int
	}{
		{"no secret", http.MethodPost, "", `{}`, 401},
		{"wrong secret", http.MethodPost, "nope", `{}`, 401},
		{"too big", http.MethodPost, "s3cret", big, 413},
		{"get", http.MethodGet, "s3cret", ``, 405},
	}
	for _, c := range cases {
		code, calls := post(t, c.method, c.secret, c.body)
		if code != c.want || len(calls) != 0 {
			t.Errorf("%s: code=%d want %d calls=%v", c.name, code, c.want, calls)
		}
	}
}

type fired struct {
	ids  []int
	full bool
}

func TestDebouncerCoalesces(t *testing.T) {
	ch := make(chan fired, 4)
	d := NewDebouncer(30*time.Millisecond, time.Second, func(ids []int, full bool) { ch <- fired{ids, full} })
	defer d.Stop()
	for _, id := range []int{1, 2, 1} {
		d.Add(id, false)
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case f := <-ch:
		if !reflect.DeepEqual(f.ids, []int{1, 2}) || f.full {
			t.Fatalf("got %+v", f)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no fire")
	}
	select {
	case f := <-ch:
		t.Fatalf("second fire %+v", f)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestDebouncerFullAndStop(t *testing.T) {
	ch := make(chan fired, 4)
	d := NewDebouncer(20*time.Millisecond, time.Second, func(ids []int, full bool) { ch <- fired{ids, full} })
	d.Add(5, false)
	d.Add(0, true)
	select {
	case f := <-ch:
		if !reflect.DeepEqual(f.ids, []int{5}) || !f.full {
			t.Fatalf("got %+v", f)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no fire")
	}
	d.Stop()
	d.Add(1, false)
	select {
	case f := <-ch:
		t.Fatalf("fired after stop %+v", f)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestDebouncerMaxDelay(t *testing.T) {
	ch := make(chan time.Time, 16)
	// Adds every 10 ms keep the 300 ms quiet timer from firing during the burst; only the 80 ms ceiling can.
	d := NewDebouncer(300*time.Millisecond, 80*time.Millisecond, func([]int, bool) { ch <- time.Now() })
	defer d.Stop()
	start := time.Now()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			d.Add(i, false)
			time.Sleep(10 * time.Millisecond)
		}
	}()
	select {
	case at := <-ch:
		if at.Sub(start) >= 250*time.Millisecond {
			t.Fatalf("first fire too late: %v", at.Sub(start))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no fire")
	}
	wg.Wait()
}

func TestHandlerRejectsEmptySecret(t *testing.T) {
	called := false
	h := Handler("", func(int, bool) { called = true })
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{}`)))
	if rec.Code != 401 || called {
		t.Fatalf("code=%d called=%v", rec.Code, called)
	}
}
