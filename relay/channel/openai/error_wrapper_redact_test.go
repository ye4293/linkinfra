package openai

import (
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
)

// 返回给用户的错误不带渠道的地址和端口；业务错误原样保留。
func TestErrorWrapperRedactsNetworkDetails(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	_, dialErr := http.Post("http://"+addr+"/secret-path/v1/chat/completions", "application/json", nil)

	wrapped := ErrorWrapper(fmt.Errorf("do request failed: %w", dialErr), "do_request_failed", http.StatusInternalServerError)
	if strings.Contains(wrapped.Error.Message, addr) || strings.Contains(wrapped.Error.Message, "secret-path") {
		t.Fatalf("message leaks upstream details: %s", wrapped.Error.Message)
	}
	if !strings.Contains(wrapped.Error.Message, "connection refused") || wrapped.Error.Code != "do_request_failed" {
		t.Fatalf("unexpected error: %+v", wrapped.Error)
	}

	plain := ErrorWrapper(fmt.Errorf("model not found"), "model_not_found", http.StatusBadRequest)
	if plain.Error.Message != "model not found" {
		t.Fatalf("business error changed: %s", plain.Error.Message)
	}
}
