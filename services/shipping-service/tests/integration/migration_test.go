//go:build integration

package integration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/carrier"
)

// The shipment migrations can be taken down and applied again. (Down is for local development
// only.) 000003 refuses to go down while a cancelled order exists.
func TestShipmentMigrationsDownAndUp(t *testing.T) {
	ctx := context.Background()
	exec := func(name string) error {
		t.Helper()
		sql, err := os.ReadFile(filepath.Join("..", "..", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		_, err = pool.Exec(ctx, string(sql))
		return err
	}
	must := func(name string) {
		t.Helper()
		if err := exec(name); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	exists := func(names ...string) (found []bool) {
		t.Helper()
		for _, n := range names {
			var ok bool
			if err := pool.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", n).Scan(&ok); err != nil {
				t.Fatal(err)
			}
			found = append(found, ok)
		}
		return found
	}
	openIndex := func() string {
		t.Helper()
		var def string
		if err := pool.QueryRow(ctx, "SELECT indexdef FROM pg_indexes WHERE indexname = 'shipment_open_idx'").Scan(&def); err != nil {
			t.Fatal(err)
		}
		return def
	}
	all := []string{"shipment", "shipment_line", "shipment_open_idx", "cancelled_order"}

	// an order was cancelled (earlier tests did it too): down must refuse and change nothing
	uc := application.New(store, carrier.Fake{}, time.Now)
	order, _ := newShipment(t, uc)
	if _, err := uc.CancelShipment(ctx, cancelEvent(uuid(next()), order)); err != nil {
		t.Fatal(err)
	}
	if err := exec("000003_cancellation.down.sql"); err == nil || !strings.Contains(err.Error(), "cancelled orders exist") {
		t.Fatalf("down with cancelled orders: err = %v, want a refusal", err)
	}
	if got := exists(all...); !got[0] || !got[1] || !got[2] || !got[3] || statusOf(t, order) != "CANCELLED" {
		t.Fatalf("a refused down must change nothing: %v", got)
	}

	// the data of the cancellation tests goes, then the whole chain down and up again
	if _, err := pool.Exec(ctx, "DELETE FROM cancelled_order; DELETE FROM shipment WHERE status = 'CANCELLED'"); err != nil {
		t.Fatal(err)
	}
	must("000003_cancellation.down.sql")
	if got := exists(all...); !got[0] || !got[1] || !got[2] || got[3] {
		t.Fatalf("after 000003 down: %v", got)
	}
	if def := openIndex(); !strings.Contains(def, "DELIVERED") || strings.Contains(def, "CANCELLED") {
		t.Fatalf("index after 000003 down: %s", def)
	}
	must("000002_shipment.down.sql")
	must("000002_shipment.down.sql") // down is repeatable
	if got := exists(all...); got[0] || got[1] || got[2] || got[3] {
		t.Fatalf("after 000002 down: %v", got)
	}
	must("000002_shipment.up.sql")
	must("000003_cancellation.up.sql")
	if got := exists(all...); !got[0] || !got[1] || !got[2] || !got[3] {
		t.Fatalf("after up: %v", got)
	}
	if def := openIndex(); !strings.Contains(def, "CREATED") || !strings.Contains(def, "DISPATCHED") || strings.Contains(def, "DELIVERED") {
		t.Fatalf("open index after 000003 up: %s", def)
	}
	// CANCELLED is a valid status again
	order, _ = newShipment(t, uc)
	if _, err := uc.CancelShipment(ctx, cancelEvent(uuid(next()), order)); err != nil || statusOf(t, order) != "CANCELLED" {
		t.Fatalf("cancel after the migrations: %v", err)
	}
}
