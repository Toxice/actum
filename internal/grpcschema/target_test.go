package grpcschema

import "testing"

func TestParseTarget(t *testing.T) {
	got, err := ParseTarget("grpcs://Pay.Internal:443/payments.v1.Payments/GetInvoice")
	want := Target{Addr: "pay.internal:443", Host: "pay.internal", Service: "payments.v1.Payments", Method: "GetInvoice", TLS: true}
	if err != nil || got != want {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err := ParseTarget("grpc://[::1]:50051/S/M"); err != nil || got.Host != "::1" || got.Addr != "[::1]:50051" || got.TLS {
		t.Fatalf("%+v %v", got, err)
	}
	for _, bad := range []string{"", "pay:443/p.S/M", "http://h:1/p.S/M", "grpc://h/p.S/M", "grpc://h:0/p.S/M", "grpc://h:99999/p.S/M",
		"grpc://h:1", "grpc://h:1/p.S", "grpc://h:1/p.S/M/x", "grpc://h:1/p.S/M?a=1", "grpc://h:1/p.S/M#f", "grpc://u:p@h:1/p.S/M",
		"grpc://h:1/p..S/M", "grpc://h:1/p.S/a.b", "grpc://:1/p.S/M", "grpc://a%20b:1/p.S/M", "grpc://..:1/p.S/M"} {
		if _, err := ParseTarget(bad); err == nil || err.Fix == "" {
			t.Errorf("%q was accepted, or the error has no fix: %v", bad, err)
		}
	}
}
