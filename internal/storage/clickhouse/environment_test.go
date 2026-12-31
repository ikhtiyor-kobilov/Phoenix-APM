package clickhouse

import (
	"strings"
	"testing"

	"github.com/phoenix-io/phoenix/internal/model"
)

// The reads an alert rule makes: a rule for production covers the spans that
// name no environment, and every other read of an environment is exact.
func TestReadsOfAnEnvironment(t *testing.T) {
	const exact, orUnset = "deployment_env = ?", "deployment_env IN (?, '')"
	txs := []model.BusinessTransaction{{Service: "checkout", Name: "POST /pay"}}
	for name, build := range map[string]func(env string, unset bool) (string, []any){
		"services": func(env string, unset bool) (string, []any) {
			return buildServicesQuery("phoenix", model.ServiceFilter{Range: window, Environment: env, UnsetEnvironment: unset})
		},
		"transactions": func(env string, unset bool) (string, []any) {
			return buildTransactionsQuery("phoenix", model.TransactionFilter{Range: window, Environment: env, UnsetEnvironment: unset})
		},
		"transaction baselines": func(env string, unset bool) (string, []any) {
			return buildTransactionBaselinesQuery("phoenix", model.TransactionFilter{Range: window, Environment: env, UnsetEnvironment: unset})
		},
		"transaction paths": func(env string, unset bool) (string, []any) {
			return buildTransactionPathsQuery("phoenix", model.TransactionFilter{Range: window, Environment: env, UnsetEnvironment: unset}, txs)
		},
		"backends": func(env string, unset bool) (string, []any) {
			return buildBackendsQuery("phoenix", model.BackendFilter{Range: window, Environment: env, UnsetEnvironment: unset})
		},
	} {
		t.Run(name, func(t *testing.T) {
			sql, args := build("production", true)
			assertBindable(t, sql, args)
			if !strings.Contains(sql, orUnset) {
				t.Errorf("production does not cover the spans naming no environment:\n%s", sql)
			}
			sql, args = build("production", false)
			assertBindable(t, sql, args)
			if !strings.Contains(sql, exact) || strings.Contains(sql, orUnset) {
				t.Errorf("an ordinary read is not exact:\n%s", sql)
			}
			if sql, _ = build("", true); strings.Contains(sql, exact) || strings.Contains(sql, orUnset) {
				t.Errorf("a read of every environment is filtered:\n%s", sql)
			}
		})
	}
}
