package worktree

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// fakeRabbitMQ is a minimal management API keeping vhosts and permissions.
func fakeRabbitMQ(t *testing.T) (*RabbitMQ, map[string]bool, map[string]bool) {
	t.Helper()
	var mu sync.Mutex
	vhosts := map[string]bool{"/": true}
	perms := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if u, p, ok := r.BasicAuth(); !ok || u != "guest" || p != "guest" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		path := r.URL.EscapedPath()
		const vh, pm = "/api/vhosts/", "/api/permissions/"
		switch {
		case len(path) > len(vh) && path[:len(vh)] == vh:
			name := r.URL.Path[len(vh):]
			switch r.Method {
			case http.MethodGet:
				if !vhosts[name] {
					w.WriteHeader(http.StatusNotFound)
				}
			case http.MethodPut:
				status := http.StatusNoContent
				if !vhosts[name] {
					status = http.StatusCreated
				}
				vhosts[name] = true
				w.WriteHeader(status)
			case http.MethodDelete:
				if !vhosts[name] {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				delete(vhosts, name)
				w.WriteHeader(http.StatusNoContent)
			}
		case len(path) > len(pm) && path[:len(pm)] == pm && r.Method == http.MethodPut:
			perms[r.URL.Path[len(pm):]] = true
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	return &RabbitMQ{BaseURL: srv.URL, User: "guest", Password: "guest"}, vhosts, perms
}

func TestRabbitMQVhost(t *testing.T) {
	r, vhosts, perms := fakeRabbitMQ(t)

	created, err := r.EnsureVhost("shop_qa")
	if err != nil || !created {
		t.Fatalf("EnsureVhost = %v, %v; want created", created, err)
	}
	if !vhosts["shop_qa"] || !perms["shop_qa/guest"] {
		t.Errorf("vhost %v / permissions %v not set", vhosts, perms)
	}
	if created, err := r.EnsureVhost("shop_qa"); err != nil || created {
		t.Errorf("second EnsureVhost = %v, %v; want existing", created, err)
	}

	if removed, err := r.DeleteVhost("shop_qa"); err != nil || !removed {
		t.Errorf("DeleteVhost = %v, %v; want removed", removed, err)
	}
	if removed, err := r.DeleteVhost("shop_qa"); err != nil || removed {
		t.Errorf("second DeleteVhost = %v, %v; want not found", removed, err)
	}
	if !vhosts["/"] {
		t.Error("default vhost must be left alone")
	}

	r.Password = "wrong"
	if _, err := r.EnsureVhost("shop_qa"); err == nil {
		t.Error("expected an error for rejected credentials")
	}
}
