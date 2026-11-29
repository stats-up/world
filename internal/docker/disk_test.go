package docker

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fakeClient(t *testing.T, handle func(r *http.Request) string) *Client {
	return &Client{http: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(handle(r))), Request: r}, nil
	})}}
}

func TestDiskCalls(t *testing.T) {
	var got []string
	c := fakeClient(t, func(r *http.Request) string {
		got = append(got, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		switch r.URL.Path {
		case "/system/df":
			return `{"LayersSize":100,"Images":[{"Id":"a","RepoTags":["<none>:<none>"],"Size":5,"Containers":0}],
				"Volumes":[{"Name":"v","UsageData":{"Size":7,"RefCount":0}}],"BuildCache":[{"ID":"b","Size":9,"InUse":true}]}`
		default:
			return `{"SpaceReclaimed":42}`
		}
	})
	ctx := context.Background()
	u, err := c.DiskUsage(ctx)
	if err != nil || u.LayersSize != 100 || !u.Images[0].Dangling() || u.Volumes[0].Size() != 7 || u.Volumes[0].InUse() || !u.BuildCache[0].InUse {
		t.Fatalf("%+v %v", u, err)
	}
	if n, err := c.BuildCachePrune(ctx, 10<<30); err != nil || n != 42 {
		t.Fatal(n, err)
	}
	if n, err := c.ImagesPruneDangling(ctx); err != nil || n != 42 {
		t.Fatal(n, err)
	}
	if !strings.Contains(got[1], "POST /build/prune?") || !strings.Contains(got[1], "max-used-space=10737418240") {
		t.Errorf("build prune: %s", got[1])
	}
	if !strings.Contains(got[2], "POST /images/prune?filters=") || !strings.Contains(got[2], "dangling") {
		t.Errorf("image prune: %s", got[2])
	}
	if (DiskImage{RepoTags: []string{"world/a:1"}}).Dangling() {
		t.Error("imagen con nombre")
	}
}
