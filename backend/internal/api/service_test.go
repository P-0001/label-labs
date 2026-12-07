package api

import (
	"context"
	"strings"
	"testing"
)

func TestTypedServicesOpenFolderAndServeMedia(t *testing.T) {
	srv, dir := newTestServer(t)
	ctx := context.Background()

	opened, err := srv.OpenFolder(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if opened.Folder != dir || opened.Count != 2 {
		t.Fatalf("open = %#v", opened)
	}

	image, err := srv.Image(ctx, "a.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if string(image.Data) != "fake" || !strings.HasPrefix(image.MIME, "image/jpeg") {
		t.Fatalf("media = %q, %q", image.Data, image.MIME)
	}

	classes, err := srv.LoadClasses(ctx)
	if err != nil || classes.Classes == nil {
		t.Fatalf("classes = %#v, %v", classes, err)
	}
}

func TestTypedServicesRequireOpenFolder(t *testing.T) {
	srv, _ := newTestServer(t)
	if _, err := srv.LoadClasses(context.Background()); err == nil || err.Error() != "No folder opened" {
		t.Fatalf("structured error = %v", err)
	}
}

func TestBroadcastEventSinkReceivesCopy(t *testing.T) {
	srv, _ := newTestServer(t)
	got := make(chan map[string]any, 1)
	srv.SetEventSink(func(topic string, data map[string]any) {
		if topic != "folder" {
			t.Errorf("topic = %q", topic)
		}
		got <- data
	})
	data := map[string]any{"done": 1}
	srv.Broadcast("folder", data)
	received := <-got
	data["done"] = 2
	if received["done"] != 1 {
		t.Fatalf("sink data was not copied: %#v", received)
	}
}
