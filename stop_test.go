package appkit

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

type slowApp struct{ left error }

func (*slowApp) Handler() http.Handler { return nil }
func (a *slowApp) Close(ctx context.Context) error {
	a.left = ctx.Err()
	return nil
}

func TestStopLeavesTimeForJobs(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	inside, end := make(chan bool), make(chan bool)
	defer close(end)
	server := &http.Server{Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { close(inside); <-end })}
	go server.Serve(listener)
	go http.Get("http://" + listener.Addr().String())
	<-inside
	app := &slowApp{}
	if err := stopApp(server, app, 50*time.Millisecond, time.Second); err == nil {
		t.Error("no error about the open page")
	}
	if app.left != nil {
		t.Error("the jobs got no time: ", app.left)
	}
}
