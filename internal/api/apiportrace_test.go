package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/jollaman999/tunnel-manager/internal/settings"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// racedPort is the port both sides of the tests below ask for.
const racedPort = 15999

// portSave is the save of api_port that saveAPIPortAfterRead runs. rec and err
// are read once done is closed.
type portSave struct {
	fired atomic.Bool
	done  chan struct{}
	rec   *httptest.ResponseRecorder
	err   error
}

// saveAPIPortAfterRead has the first read of the settings from here on followed
// by a save of racedPort as api_port, through the handler of the Settings
// screen. A read outside a transaction is held until the save has been
// answered, which puts it between that read and whatever the caller writes. A
// read inside one holds the only connection of the pool, so the save waits for
// it to end, and the caller is let go on.
func saveAPIPortAfterRead(t *testing.T, db *gorm.DB) *portSave {
	t.Helper()

	screen, _, _, _ := newSettingsHandler(t, db)
	save := &portSave{done: make(chan struct{}), rec: httptest.NewRecorder()}

	req := httptest.NewRequest(http.MethodPut, "/api/settings",
		strings.NewReader(`{"api_port":`+strconv.Itoa(racedPort)+`}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	c := echo.New().NewContext(req, save.rec)

	err := db.Callback().Query().After("gorm:query").Register("test:save_api_port", func(tx *gorm.DB) {
		if tx.Statement.Table != "settings" || !save.fired.CompareAndSwap(false, true) {
			return
		}

		go func() {
			defer close(save.done)

			save.err = screen.UpdateSettings(c)
		}()

		_, inTransaction := tx.Statement.ConnPool.(gorm.TxCommitter)
		if inTransaction {
			return
		}

		select {
		case <-save.done:
		case <-time.After(10 * time.Second):
			t.Error("the save did not land between the read and the write")
		}
	})
	if err != nil {
		t.Fatalf("failed to register the callback: %v", err)
	}

	return save
}

// openedOn counts the local forwards and the SOCKS5 proxies stored on port.
func openedOn(t *testing.T, db *gorm.DB, port int) int64 {
	t.Helper()

	var forwards, proxies int64

	err := db.Model(&models.LocalForward{}).Where("local_port = ?", port).Count(&forwards).Error
	if err != nil {
		t.Fatalf("failed to count the local forwards: %v", err)
	}

	err = socksHeld(db).Where("socks_port = ?", port).Count(&proxies).Error
	if err != nil {
		t.Fatalf("failed to count the SOCKS5 proxies: %v", err)
	}

	return forwards + proxies
}

// TestAPortIsNotStoredBesideAnAPIPortSavedMeanwhile puts a save of api_port
// right after the read of the settings that each write of a local forward or a
// SOCKS5 proxy checks its port against. Whichever of the two is stored first,
// the other is refused under the code it is refused under when nothing races.
func TestAPortIsNotStoredBesideAnAPIPortSavedMeanwhile(t *testing.T) {
	port := strconv.Itoa(racedPort)
	forward := `{"local_port":` + port + `,"target_address":"127.0.0.1","target_port":5432}`

	// onHandler is a case that runs one method of Handler against one Host
	// that carries a local forward on another port.
	onHandler := func(run func(*testing.T, *Handler) *httptest.ResponseRecorder) func(*testing.T) (*gorm.DB,
		func() *httptest.ResponseRecorder) {
		return func(t *testing.T) (*gorm.DB, func() *httptest.ResponseRecorder) {
			db := newSocksDB(t, []models.Host{statusHost(1, true)},
				[]models.LocalForward{storedLocalForward(1, 1, 15432)})
			h := NewHandler(db, &wakeRecorder{tx: &txConnPool{}}, zap.NewNop(), newTestCipher(t))

			return db, func() *httptest.ResponseRecorder { return run(t, h) }
		}
	}

	onImport := func(host hostContent) func(*testing.T) (*gorm.DB, func() *httptest.ResponseRecorder) {
		return func(t *testing.T) (*gorm.DB, func() *httptest.ResponseRecorder) {
			install := newTransferInstall(t)

			sqlDB, err := install.db.DB()
			if err != nil {
				t.Fatalf("failed to reach the connection pool: %v", err)
			}

			sqlDB.SetMaxOpenConns(1)

			file := sealedTunnelsFile(t, install, tunnelsContent{Hosts: []hostContent{host}}, testExportPassword)

			return install.db, func() *httptest.ResponseRecorder {
				return install.importTunnels(t, file, testExportPassword)
			}
		}
	}

	forwarding := passwordHost("192.0.2.10")
	forwarding.LocalForwards = []localForwardContent{
		{LocalPort: racedPort, TargetAddress: "192.0.2.30", TargetPort: 443}}

	tests := []struct {
		name string
		// start builds the installation and hands back its database and the
		// request that opens racedPort.
		start func(*testing.T) (*gorm.DB, func() *httptest.ResponseRecorder)
		// refused is the code of the request when the save came first, and
		// saveRefused the code of the save when the request did.
		refused     errorCode
		saveRefused errorCode
	}{
		{"create a local forward", onHandler(func(t *testing.T, h *Handler) *httptest.ResponseRecorder {
			c, rec := localForwardRequest(t, http.MethodPost, "/api/host/1/local-forward", forward, "1")

			err := h.CreateHostLocalForward(c)
			if err != nil {
				t.Fatalf("CreateHostLocalForward returned error: %v", err)
			}

			return rec
		}), errLocalForwardPortIsAPIPort, errSettingsAPIPortLocalForward},
		{"update a local forward", onHandler(func(t *testing.T, h *Handler) *httptest.ResponseRecorder {
			c, rec := localForwardRowRequest(t, http.MethodPut, "/api/host/1/local-forward/1", forward, "1", "1")

			err := h.UpdateLocalForward(c)
			if err != nil {
				t.Fatalf("UpdateLocalForward returned error: %v", err)
			}

			return rec
		}), errLocalForwardPortIsAPIPort, errSettingsAPIPortLocalForward},
		{"create a Host with a proxy", onHandler(func(t *testing.T, h *Handler) *httptest.ResponseRecorder {
			c, rec := createRequest(t, "/api/host", createHostBody(t, "192.0.2.50",
				map[string]interface{}{"socks_enabled": true, "socks_port": racedPort}))

			err := h.CreateHost(c)
			if err != nil {
				t.Fatalf("CreateHost returned error: %v", err)
			}

			return rec
		}), errHostSocksPortIsAPIPort, errSettingsAPIPortSocks},
		{"switch the proxy of a Host on", onHandler(func(t *testing.T, h *Handler) *httptest.ResponseRecorder {
			return updateHost(t, h, `{"socks_enabled":true,"socks_port":`+port+`}`)
		}), errHostSocksPortIsAPIPort, errSettingsAPIPortSocks},
		{"import a local forward", onImport(forwarding),
			errImportLocalForwardAPIPort, errSettingsAPIPortLocalForward},
		{"import a proxy", onImport(withSocks(passwordHost("192.0.2.10"), racedPort, "", "")),
			errImportSocksAPIPort, errSettingsAPIPortSocks},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db, request := tc.start(t)
			save := saveAPIPortAfterRead(t, db)

			rec := request()

			if !save.fired.Load() {
				t.Fatal("the request did not read the settings")
			}

			select {
			case <-save.done:
			case <-time.After(10 * time.Second):
				t.Fatal("the save was not answered")
			}
			if save.err != nil {
				t.Fatalf("UpdateSettings returned error: %v", save.err)
			}

			stored, err := settings.Load(db)
			if err != nil {
				t.Fatalf("failed to read the settings: %v", err)
			}

			opened := openedOn(t, db, racedPort)
			if opened != 0 && stored.APIPort == racedPort {
				t.Fatalf("port %d is stored as api_port and opened by %d rows. The request answered %d, the save %d",
					racedPort, opened, rec.Code, save.rec.Code)
			}

			if stored.APIPort == racedPort {
				if rec.Code != http.StatusConflict || readRefusalCode(t, rec) != string(tc.refused) {
					t.Errorf("the request answered %d, want %d under %s: %s", rec.Code, http.StatusConflict,
						tc.refused, rec.Body.String())
				}
				return
			}

			if opened != 1 || rec.Code >= http.StatusBadRequest {
				t.Errorf("the request answered %d and %d rows are on port %d, want a success and 1: %s",
					rec.Code, opened, racedPort, rec.Body.String())
			}
			if save.rec.Code != http.StatusConflict || readRefusalCode(t, save.rec) != string(tc.saveRefused) {
				t.Errorf("the save answered %d, want %d under %s: %s", save.rec.Code, http.StatusConflict,
					tc.saveRefused, save.rec.Body.String())
			}
		})
	}
}
