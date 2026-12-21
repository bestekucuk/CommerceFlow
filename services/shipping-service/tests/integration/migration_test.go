//go:build integration

package integration

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// 000002 can be taken down and applied again. (Down is for local development only.)
func TestShipmentMigrationDownAndUp(t *testing.T) {
	ctx := context.Background()
	run := func(name string) {
		t.Helper()
		sql, err := os.ReadFile(filepath.Join("..", "..", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	exists := func() (shipment, line, index bool) {
		t.Helper()
		const q = "SELECT to_regclass('shipment') IS NOT NULL, to_regclass('shipment_line') IS NOT NULL, to_regclass('shipment_open_idx') IS NOT NULL"
		if err := pool.QueryRow(ctx, q).Scan(&shipment, &line, &index); err != nil {
			t.Fatal(err)
		}
		return
	}
	if a, b, c := exists(); !a || !b || !c {
		t.Fatalf("before: shipment=%v line=%v index=%v", a, b, c)
	}
	run("000002_shipment.down.sql")
	if a, b, c := exists(); a || b || c {
		t.Fatalf("after down: shipment=%v line=%v index=%v", a, b, c)
	}
	run("000002_shipment.down.sql") // down is repeatable
	run("000002_shipment.up.sql")
	if a, b, c := exists(); !a || !b || !c {
		t.Fatalf("after up: shipment=%v line=%v index=%v", a, b, c)
	}
}
