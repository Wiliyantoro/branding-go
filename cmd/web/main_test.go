package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLimit(t *testing.T) {
	if got := limit("abcdefghij", 5); got != "abcde..." {
		t.Fatalf("limit: %s", got)
	}
	if got := limit("abc", 5); got != "abc" {
		t.Fatalf("limit short: %s", got)
	}
}

func TestSubstr(t *testing.T) {
	if got := substr("hello", 0, 2); got != "he" {
		t.Fatalf("substr: %s", got)
	}
	if got := substr("hello", 10, 2); got != "" {
		t.Fatalf("substr oob: %s", got)
	}
}

func TestUpper2(t *testing.T) {
	if got := upper2("wiliyantoro"); got != "WI" {
		t.Fatalf("upper2: %s", got)
	}
}

func TestSecurityHeaders(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	ts := httptest.NewServer(securityHeaders(inner))
	defer ts.Close()
	resp, err := http.Get(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("xfo missing")
	}
	if resp.Header.Get("Strict-Transport-Security") == "" {
		t.Fatalf("hsts missing")
	}
	if resp.Header.Get("Content-Security-Policy") == "" {
		t.Fatalf("csp missing")
	}
}
