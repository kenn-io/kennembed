package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"go.kenn.io/kit/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
)

// Configure process-wide providers only in the standalone server. Embedded
// callers own their providers, and client commands never start an exporter.
func startTelemetry(ctx context.Context) (func(), error) {
	if strings.EqualFold(os.Getenv("OTEL_SDK_DISABLED"), "true") {
		return func() {}, nil
	}
	var options []telemetry.Option
	if os.Getenv("OTEL_SERVICE_NAME") == "" && !strings.Contains(os.Getenv("OTEL_RESOURCE_ATTRIBUTES"), "service.name=") {
		options = append(options, telemetry.WithResourceOptions(resource.WithAttributes(attribute.String("service.name", "kennembed"))))
	}
	shutdown, err := telemetry.Init(ctx, options...)
	if err != nil {
		return nil, err
	}
	return func() {
		// The server context is canceled before queued measurements drain.
		flush, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := shutdown(flush); err != nil {
			fmt.Fprintln(os.Stderr, "kennembed: flush OpenTelemetry:", err)
		}
	}, nil
}
