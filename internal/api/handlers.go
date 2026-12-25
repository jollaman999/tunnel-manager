package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jollaman999/tunnel-manager/internal/crypto"
	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/jollaman999/tunnel-manager/internal/tunnel"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// tunnelManager is what the handlers need from the tunnel manager. They write
// rows and ask for a reconcile pass; starting and stopping tunnels is the work
// of the loop, so nothing here does it.
type tunnelManager interface {
	// WakeReconcile asks for a reconcile pass. It is called once the
	// transaction is committed, because a pass reads the rows and a pass that
	// runs before the commit does not see them.
	WakeReconcile()
	// DesiredTunnelCount reports how many tunnels should be running. It is
	// taken from the manager rather than counted here, so the state the status
	// is reported against is the one the loop works towards. It is what the
	// last reconcile pass wanted, so a write shows in it once the pass the
	// write wakes has run.
	DesiredTunnelCount() (int, error)
	// DesiredLocalForwardCount reports how many local forwards should be
	// running, counted by the manager for the reason DesiredTunnelCount is.
	DesiredLocalForwardCount() (int, error)
	GetAllTunnels() (*[]models.Tunnel, error)
	GetHostTunnels(hostID uint) (*[]models.Tunnel, error)
	// LocalForwardStatuses reports what every running local forward says
	// about itself, keyed by row. It is kept in memory by the manager rather
	// than in a table, so it is asked for here and not read from the rows.
	LocalForwardStatuses() map[tunnel.LocalForwardKey]tunnel.LocalForwardState
	// SocksStatuses reports what every running SOCKS5 proxy says about
	// itself, keyed by Host, for the reason LocalForwardStatuses is asked for.
	SocksStatuses() map[uint]tunnel.SocksState
	// RequestReconnect asks the loop to drop every connection of one Host and
	// make it again, and reports what was running over it when it was asked.
	RequestReconnect(hostID uint) tunnel.ReconnectCounts
	// SetForwardSSHConnections puts how many SSH connections a local forward
	// or a SOCKS5 proxy may hold onto the running forwards, which read it every
	// time one of them would open one more. A settings import calls it for the
	// one setting it puts into place.
	SetForwardSSHConnections(n int)
}

type Handler struct {
	db      *gorm.DB
	manager tunnelManager
	logger  *zap.Logger
	cipher  *crypto.Cipher
	// runningAPIPort is the port this process listens on, which differs from
	// the stored api_port when that one was taken at startup. It is 0 until
	// SetRunningAPIPort is called, and a local port is then held to the stored
	// api_port alone.
	runningAPIPort int
}

func NewHandler(db *gorm.DB, manager tunnelManager, logger *zap.Logger, cipher *crypto.Cipher) *Handler {
	return &Handler{
		db:      db,
		manager: manager,
		logger:  logger,
		cipher:  cipher,
	}
}

// SetRunningAPIPort tells the handler the port this process listens on. It is
// called once, after the listener is opened and before anything is served, so
// the field is not written while a request reads it.
func (h *Handler) SetRunningAPIPort(port int) {
	h.runningAPIPort = port
}

// pageSizes are the sizes a list request may ask a page in. The size is taken
// from this list rather than as any number the request carries, because a free
// size is a way to ask for every row in one answer, which is the load the
// paging is here to keep off the database and off the screen.
var pageSizes = []int{10, 20, 30, 50, 100}

// defaultPageSize is the size a request that names none is answered in.
const defaultPageSize = 10

// listPage is the page of a list a request asked for.
type listPage struct {
	number int
	size   int
}

// offset is the row the page begins at.
func (p listPage) offset() int {
	return (p.number - 1) * p.size
}

// fitTo moves the page onto the rows that are there and hands back the page the
// request is answered with.
//
// A page past the last one is not refused. Rows are deleted while a screen is
// open, so the page a client sits on can be gone by the time it asks again, and
// an error there would leave that screen with nothing where the rows that are
// left belong. It is answered with the last page instead. A list with no rows
// at all is page 1, which is the empty first page.
func (p listPage) fitTo(total int64) listPage {
	last := (total + int64(p.size) - 1) / int64(p.size)
	if last < 1 {
		last = 1
	}

	if int64(p.number) > last {
		p.number = int(last)
	}

	return p
}

// listPageOf is what a list answers with. The rows of the page carry how many
// rows there are in all and which page of which size these are, because an
// array on its own says nothing about what is not in it and a client cannot
// tell a short last page from the whole list.
type listPageOf struct {
	Items interface{} `json:"items"`
	Total int64       `json:"total"`
	Page  int         `json:"page"`
	Size  int         `json:"size"`
}

// readListPage reads the page and the size off the query string of a list
// request. A page below 1 is read as 1; what becomes of a page above the last
// one is decided by fitTo, once the rows have been counted.
//
// A size that is not one of pageSizes is refused rather than brought into
// range, and the refusal names the sizes it takes, so that no request is
// answered with a page of a size it did not ask for.
//
// The two values it can be sent wrong are two refusals rather than one with the
// reason written into it. What is wrong with a page is not what is wrong with a
// size, and a screen that shows either in its own language has to be able to
// tell them apart. The value is quoted where it is handed over, because the
// English sentence quotes it and the quoting is what marks where it ends.
func readListPage(c *echo.Context) (listPage, *refusal) {
	page := listPage{number: 1, size: defaultPageSize}

	raw := c.QueryParam("page")
	if raw != "" {
		number, err := strconv.Atoi(raw)
		if err != nil {
			return listPage{}, refuse(http.StatusBadRequest, errListPageNotANumber,
				errorArgs{"page": strconv.Quote(raw)})
		}

		if number < 1 {
			number = 1
		}

		page.number = number
	}

	raw = c.QueryParam("size")
	if raw != "" {
		size, err := strconv.Atoi(raw)
		if err != nil || !isPageSize(size) {
			return listPage{}, refuse(http.StatusBadRequest, errListSizeUnsupported,
				errorArgs{"sizes": pageSizeList(), "size": strconv.Quote(raw)})
		}

		page.size = size
	}

	return page, nil
}

// isPageSize reports whether a size is one of the sizes a page is served in.
func isPageSize(size int) bool {
	for _, allowed := range pageSizes {
		if size == allowed {
			return true
		}
	}

	return false
}

// pageSizeList is pageSizes as the refusal above names them, built from the
// list itself so that a size added to it is a size the message says.
func pageSizeList() string {
	sizes := make([]string, 0, len(pageSizes))
	for _, size := range pageSizes {
		sizes = append(sizes, strconv.Itoa(size))
	}

	return strings.Join(sizes, ", ")
}

// badListPage answers a page or a size the request cannot be served with. It
// carries what is wrong with it: the request is the thing that is wrong, and
// the client is the one that can put it right.
//
// readListPage hands back the refusal already named, rather than an error this
// would have to read the text of, so that the two ways a page can be wrong stay
// two refusals on the way out.
func badListPage(c *echo.Context, refused *refusal) error {
	return refused.answer(c)
}

// sealPassword returns the password of a Host as it is stored. An empty
// password stays empty rather than being sealed: a Host may carry a private key
// and no password, and a sealed empty string is a value the row holds, which
// would have the tunnel offer an empty password to the Host.
func (h *Handler) sealPassword(password string) (string, error) {
	if password == "" {
		return "", nil
	}

	return h.cipher.Encrypt(password)
}

// keyParseSlots bounds how many passphrase-protected keys are opened at once
// across the API. Opening one runs the key's KDF, which is slow on purpose and
// whose rounds the key itself carries, so a caller with a Host-writing token
// that sends many at once would otherwise set that many cores working for as
// long as each takes. One at a time keeps the cost to a single core, the way
// crypto.passwordOpenSlots keeps the opening of an imported file to one. It
// gates only the keys the API is handed: the keys stored Hosts are opened with
// are read on the tunnel path, which is cached per Host and not reached here.
//
// A key with no passphrase does not run the KDF, so it takes no slot and its
// check stays unserialized.
var keyParseSlots = make(chan struct{}, 1)

// sealPrivateKey checks the private key and the passphrase that were handed in
// and returns the two as they are stored. An empty key gives two empty values,
// which is a Host registered without one.
//
// The key is parsed here, with the passphrase, so that what reaches the row is
// a key that opens. What comes back for a key that does not is a
// tunnel.KeyError naming what is wrong with it; everything else is a failure of
// this process.
func (h *Handler) sealPrivateKey(keyPEM string, passphrase string) (string, string, error) {
	keyPEM = strings.TrimSpace(keyPEM)
	if keyPEM == "" {
		return "", "", nil
	}

	// Only a key sent with a passphrase runs the KDF, so only it takes the
	// slot: a key without one is parsed straight and a wrong-but-cheap check
	// is not made to wait behind a run of the KDF.
	if passphrase != "" {
		keyParseSlots <- struct{}{}
		defer func() { <-keyParseSlots }()
	}

	_, err := tunnel.ParsePrivateKey(keyPEM, passphrase)
	if err != nil {
		return "", "", err
	}

	sealedKey, err := h.cipher.Encrypt(keyPEM)
	if err != nil {
		return "", "", err
	}

	// The passphrase is stored only when there is one. A key that needs none
	// leaves the column empty rather than holding a sealed empty string.
	sealedPassphrase := ""
	if passphrase != "" {
		sealedPassphrase, err = h.cipher.Encrypt(passphrase)
		if err != nil {
			return "", "", err
		}
	}

	return sealedKey, sealedPassphrase, nil
}

// keyRefused answers a key that was not stored. A refusal of the key itself
// carries what is wrong with it, because that is what says which box to go back
// to and what to do about it, and it is built from what was checked rather than
// from anything inside this process. Everything else is answered as a failure
// and written to the log, where the key and the passphrase never appear.
// The code is handed in rather than a prefix, because the sentence a create
// and an update are refused with differ in more than a language that is not
// this one can be expected to put back together.
func (h *Handler) keyRefused(c *echo.Context, err error, code errorCode) error {
	var refused *tunnel.KeyError
	if errors.As(err, &refused) {
		return failure(c, http.StatusBadRequest, code, errorArgs{"reason": refused.Error()})
	}

	h.logger.Error("failed to encrypt the private key of the Host",
		logid.HostPrivateKeyEncryptFailed.Field(),
		zap.Error(err))

	return failure(c, http.StatusInternalServerError, errHostKeyEncryptFailed)
}

// wantsAssignments is what a create request asked about the assignments it
// makes. A request that did not mention the field asks for them: every Host
// carried every service port before the assignments were rows of their own, a
// row with none runs no tunnel, and a client written before the field existed
// sends nothing. The field is a pointer so that "no assignments" can be told
// from "did not say", which is the whole of why it is one.
func wantsAssignments(asked *bool) bool {
	if asked == nil {
		return true
	}

	return *asked
}

// renamedFieldRefused refuses a JSON body that still carries a field under the
// name it had before it was renamed. The request struct no longer has a field
// under the old name, so the decoder drops it without a word: a create is then
// refused for the new field being missing, which does not say why, and an
// update answers 200 having changed nothing the client asked it to change.
//
// A body that carries both names is refused as well. The old one is there
// because the client was written against the old API, and the rule stays the
// one it is: the old name is never read, so a request that sends it is told.
//
// The body is read once and put back, so that the Bind after it reads the same
// bytes. Only a JSON body is looked at, which is the only kind the struct is
// decoded from by name; one that is not an object is left for Bind to refuse.
// A body is JSON by the rule Bind reads the media type with: the part before
// any ';', trimmed, and exactly application/json. A type that only starts with
// it, such as application/json-patch+json, is one Bind refuses as unsupported,
// and it is left to do so.
// Keys are matched without regard to case, because that is how encoding/json
// matched them to the old field.
func renamedFieldRefused(c *echo.Context, old string, current string) *refusal {
	key, refused := bodyFieldKey(c, old)
	if refused != nil {
		return refused
	}

	if key != "" {
		return refuse(http.StatusBadRequest, errRequestFieldRenamed, errorArgs{"old": key, "new": current})
	}

	return nil
}

// bodyFieldKey is the key under which a JSON body carries the field name, or
// "" when it does not carry it. The key is there whatever its value is, null
// included, which a pointer field the body is decoded into cannot tell from a
// key that is left out.
//
// It reads the body the way renamedFieldRefused says: once and put back, only a
// JSON object under application/json, and keys matched without regard to case.
func bodyFieldKey(c *echo.Context, name string) (string, *refusal) {
	request := c.Request()
	if request.Body == nil || request.ContentLength == 0 {
		return "", nil
	}

	base, _, _ := strings.Cut(request.Header.Get(echo.HeaderContentType), ";")
	if strings.TrimSpace(base) != echo.MIMEApplicationJSON {
		return "", nil
	}

	body, err := io.ReadAll(request.Body)
	if err != nil {
		return "", unreadableBody(err)
	}

	request.Body = io.NopCloser(bytes.NewReader(body))

	var fields map[string]json.RawMessage

	err = json.Unmarshal(body, &fields)
	if err != nil {
		return "", nil
	}

	for key := range fields {
		if strings.EqualFold(key, name) {
			return key, nil
		}
	}

	return "", nil
}

// nextHostID is the number the next Host is registered under.
//
// It is one past the largest in use, which is what the column would hand out if
// it were not AUTOINCREMENT. What that changes is a Host deleted from the end:
// the number it held is free again and the next registration takes it, instead
// of the count climbing away from how many Hosts there are.
//
// A gap in the middle is left alone, though the same query could fill it. The
// number of a Host is what the Status screen, the host key panel and the log
// file call it by, and one handed back in the middle would put a newly
// registered Host among the older ones on every screen that lists them by
// number, under a number an older log line already used for something else.
// Taken from the end, the number that comes back is the one just given up, and
// a new Host is still the last of the list.
//
// It is read inside the transaction that writes the Host. The pool holds one
// connection, so a second registration cannot read the same answer.
func nextHostID(tx *gorm.DB) (uint, error) {
	// Only the number is read, of only the last row. The rest of a Host is the
	// sealed password and the sealed key, and none of it is wanted here.
	//
	// Find and not First: a table with nothing in it is the ordinary case on a
	// fresh installation, and First calls that an error. What it leaves behind
	// is the zero, which is the number before the first.
	var last models.Host

	err := tx.Model(&models.Host{}).Select("id").Order("id desc").Limit(1).Find(&last).Error
	if err != nil {
		return 0, err
	}

	return last.ID + 1, nil
}

// hostAddressKey is the address of a Host as two Hosts are compared on: what is
// stored and shown stays as it was typed. An IP address is written the one way
// netip writes it, so that 2001:0db8:0::1 and 2001:DB8::1 are the same, and an
// IPv4 address in the IPv4-mapped IPv6 form is the IPv4 address, since that is
// what a connection to it is made to. A zone is kept as it is. Anything else is
// a host name, which is read without regard to case, and a single trailing dot
// is dropped, since it only says the name is fully qualified.
func hostAddressKey(address string) string {
	ip, err := netip.ParseAddr(address)
	if err == nil {
		return ip.Unmap().String()
	}

	return strings.ToLower(strings.TrimSuffix(address, "."))
}

// hostAddressRefused refuses the address and SSH port a Host is being given
// when another Host is registered on the two already. self is the Host being
// updated, and zero for one being registered. The addresses are compared as
// hostAddressKey writes them, which the unique index of the two columns does
// not, so every Host on the port is read, in one read, and compared here. What
// this turns into a refusal naming the Host that holds them is what the write
// would otherwise either fail on as a database error or store twice.
//
// A non-nil error is a failed read, as it is for socksPortRefused.
func hostAddressRefused(tx *gorm.DB, self uint, address string, port int) (*refusal, error) {
	var onPort []models.Host

	err := tx.Select("id", "address").Where("port = ? AND id <> ?", port, self).
		Order("id").Find(&onPort).Error
	if err != nil {
		return nil, err
	}

	key := hostAddressKey(address)
	for _, holder := range onPort {
		if hostAddressKey(holder.Address) != key {
			continue
		}

		return refuse(http.StatusConflict, errHostAddressTaken, errorArgs{
			"address": address,
			"port":    strconv.Itoa(port),
			"host_id": strconv.FormatUint(uint64(holder.ID), 10),
		}), nil
	}

	return nil, nil
}

// hostWriteRefused turns a write of a Host that failed on the unique index of
// its address and SSH port into the refusal hostAddressRefused gives, which is
// what a Host stored by another request between that check and the write comes
// to. The driver is what says which failure it was, so no error text is read.
// Any other failure, or one after which no Host holds the two, is handed back
// as nil for the caller to answer as the failed write it is.
func hostWriteRefused(tx *gorm.DB, writeErr error, self uint, address string, port int) *refusal {
	translator, ok := tx.Dialector.(gorm.ErrorTranslator)
	if !ok || !errors.Is(translator.Translate(writeErr), gorm.ErrDuplicatedKey) {
		return nil
	}

	refused, err := hostAddressRefused(tx, self, address, port)
	if err != nil {
		return nil
	}

	return refused
}

// @Summary      Register a Host
// @Description  address is a host name or an IP address. A name is resolved each time the Host is connected to.
// @Description  enabled is optional and a Host that does not say is enabled.
// @Description  bind_scope is what every assignment this registration makes is opened to: loopback, wildcard, or left out for the wildcard. It is read only when the assignments are made.
// @Description  socks_enabled switches on the SOCKS5 proxy of the Host, which needs socks_port. socks_bind_scope is loopback, wildcard, or left out for loopback. socks_allowed_sources is the addresses and CIDR blocks a client may connect from, separated by commas or spaces; empty lets every address in.
// @Description  jump_host_ids is the jump route: the ids of the registered Hosts to use as jump hosts, in order, at most 8. Left out, the Host is reached directly.
// @Tags         hosts
// @Accept   json
// @Produce  json
// @Security  CSRFToken
// @Param   body  body  models.CreateHostRequest  true  "The Host to register"
// @Success  201  {object}  models.Response{data=api.hostView}  "The Host as registered. A token made without the read scope is answered with data holding the id alone"
// @Failure  400  {object}  api.errorBody  "The body is refused, carries the old name ip in place of address, the private key cannot be read, the SOCKS5 proxy is switched on without a port or with allowed sources that do not read, or the jump route names a Host that is not registered, names one twice or is longer than 8"
// @Failure  409  {object}  api.errorBody  "Another Host is registered on the address and SSH port, the addresses compared without regard to case or to how an IP address is written, or socks_port is the port of this server, of the SOCKS5 proxy of another Host or of a local forward. A token made without the read scope is told the Host that opens the port by its id alone, in error_args.host"
// @Router       /host [post]
func (h *Handler) CreateHost(c *echo.Context) error {
	refusedField := renamedFieldRefused(c, "ip", "address")
	if refusedField != nil {
		return refusedField.answer(c)
	}

	var req models.CreateHostRequest
	err := c.Bind(&req)
	if err != nil {
		return unreadableBody(err).answer(c)
	}

	err = c.Validate(&req)
	if err != nil {
		return failure(c, http.StatusBadRequest, errRequestValidationFailed, errorArgs{"reason": err.Error()})
	}

	// A Host that carries neither is one nothing can log in with. It is refused
	// here rather than by a rule on the password field, so that the message can
	// name both ways in and say that either will do.
	if req.Password == "" && strings.TrimSpace(req.PrivateKey) == "" {
		return failure(c, http.StatusBadRequest, errHostCreateNoLogin)
	}

	password, err := h.sealPassword(req.Password)
	if err != nil {
		h.logger.Error("failed to encrypt the password of the Host", logid.HostPasswordEncryptFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostPasswordEncryptFailed)
	}

	// The key is read before anything is stored, so that a key that cannot be
	// used is refused while the operator is still looking at the box they
	// pasted it into. A password is only found to be wrong by the Host that
	// refuses it, but a key has a form, and what is wrong with it can be said
	// here.
	privateKey, keyPassphrase, err := h.sealPrivateKey(req.PrivateKey, req.KeyPassphrase)
	if err != nil {
		return h.keyRefused(c, err, errHostCreateKeyRefused)
	}

	// A scope left out is this machine alone. The proxy asks for no password,
	// so opening it to other machines is a choice made by naming the wildcard,
	// not one a request makes by saying nothing.
	socksBindScope := req.SocksBindScope
	if socksBindScope == "" {
		socksBindScope = models.BindScopeLoopback
	}

	socks := models.Host{
		SocksEnabled:        req.SocksEnabled,
		SocksPort:           req.SocksPort,
		SocksBindScope:      socksBindScope,
		SocksAllowedSources: req.SocksAllowedSources,
	}

	refused := checkSocks(&socks)
	if refused != nil {
		return refused.answer(c)
	}

	tx := h.db.Begin()
	err = tx.Error
	if err != nil {
		h.logger.Error("failed to start the transaction", logid.DatabaseTransactionStartFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionBeginFailed)
	}
	defer rollbackUnlessDone(tx)

	// Read inside the transaction for the reason storedAPIPort gives, and only
	// for a Host whose proxy is switched on, since nothing else is held to it.
	apiPort := 0

	if socks.SocksEnabled {
		apiPort, err = storedAPIPort(tx)
		if err != nil {
			tx.Rollback()
			h.logger.Error("failed to read the settings", logid.SettingsReadFailed.Field(), zap.Error(err))
			return failure(c, http.StatusInternalServerError, errSettingsReadFailed)
		}
	}

	// A Host that does not say is enabled. Saying nothing is how every Host was
	// registered before the field could be sent, and a Host registered to be
	// used is the ordinary case. The field is a pointer so that a Host asked
	// for as disabled can be told from one that did not mention it at all,
	// which a plain bool cannot say.
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	host := &models.Host{
		Address:       req.Address,
		Port:          req.Port,
		User:          req.User,
		Password:      password,
		PrivateKey:    privateKey,
		KeyPassphrase: keyPassphrase,
		Description:   req.Description,
		Enabled:       enabled,

		SocksEnabled:        socks.SocksEnabled,
		SocksPort:           socks.SocksPort,
		SocksBindScope:      socks.SocksBindScope,
		SocksAllowedSources: socks.SocksAllowedSources,
	}

	// The number is chosen here rather than left to the column, so that one a
	// deleted Host gave up is handed out again. nextHostID says which one.
	host.ID, err = nextHostID(tx)
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to work out the number for a new Host",
			logid.HostNextNumberReadFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostCreateFailed)
	}

	if host.SocksEnabled {
		refused, err = socksPortRefused(tx, host.ID, host.SocksPort, apiPort, h.runningAPIPort,
			tokenLacksScope(c, TokenScopeRead))
		if err != nil {
			tx.Rollback()
			h.logger.Error("failed to fetch Hosts", logid.HostListFetchFailed.Field(),
				zap.Error(err), zap.Int("socks_port", host.SocksPort))
			return failure(c, http.StatusInternalServerError, errHostCreateFailed)
		}
		if refused != nil {
			tx.Rollback()
			return refused.answer(c)
		}
	}

	refused, err = jumpRouteRefused(tx, 0, req.JumpHostIDs)
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to fetch Hosts", logid.HostListFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostCreateFailed)
	}
	if refused != nil {
		tx.Rollback()
		return refused.answer(c)
	}

	refused, err = hostAddressRefused(tx, 0, host.Address, host.Port)
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to fetch Hosts", logid.HostListFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostCreateFailed)
	}
	if refused != nil {
		tx.Rollback()
		return refused.answer(c)
	}

	err = tx.Create(host).Error
	if err != nil {
		refused = hostWriteRefused(tx, err, 0, host.Address, host.Port)
		tx.Rollback()
		if refused != nil {
			return refused.answer(c)
		}
		h.logger.Error("failed to create Host", logid.HostCreateFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostCreateFailed)
	}

	err = writeJumpRoute(tx, host.ID, req.JumpHostIDs)
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to create Host", logid.HostCreateFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostCreateFailed)
	}

	// The assignments are written in the transaction that wrote the Host, so
	// that the two land together. A Host stored without them is one that shows
	// on the screen and carries nothing, and nothing later would notice.
	//
	// The service ports are read inside the transaction as well, for the reason
	// the update handlers read their row there: what is assigned is what is
	// stored at the moment the Host is written.
	if wantsAssignments(req.AssignAllServicePorts) {
		var spIDs []uint

		err = tx.Model(&models.ServicePort{}).Pluck("id", &spIDs).Error
		if err != nil {
			tx.Rollback()
			h.logger.Error("failed to read the service ports to assign to a new Host",
				logid.HostNewServicePortsReadFailed.Field(),
				zap.Error(err))
			return failure(c, http.StatusInternalServerError, errHostCreateServicePortsRead)
		}

		// Every assignment of the batch is opened to what the request asked
		// for. The Host holds no scope of its own, so an answer given while it
		// is being registered has nowhere to be kept but on the rows it makes,
		// and a batch written without it would be a Host on the wildcard that
		// nobody asked to put there.
		for _, spID := range spIDs {
			err = tx.Create(&models.HostServicePort{HostID: host.ID, SPID: spID, BindScope: req.BindScope,
				Enabled: true}).Error
			if err != nil {
				tx.Rollback()
				h.logger.Error("failed to assign a service port to a new Host",
					logid.HostNewServicePortAssignFailed.Field(),
					zap.Error(err), zap.Uint("host_id", host.ID), zap.Uint("service_port_id", spID))
				return failure(c, http.StatusInternalServerError, errHostCreateServicePortsStore)
			}
		}
	}

	err = tx.Commit().Error
	if err != nil {
		h.logger.Error("failed to commit the transaction", logid.DatabaseTransactionCommitFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionCommitFailed)
	}

	h.manager.WakeReconcile()

	return answerChange(c, http.StatusCreated, hostViewOf(*host, req.JumpHostIDs, h.manager.SocksStatuses()),
		changedRow{ID: host.ID})
}

// ListHosts answers one page of the Hosts, in the order they were registered
// in. The order is stated rather than left to the database, because LIMIT and
// OFFSET cut a page out of an order: rows handed back in a different order from
// one read to the next would put one Host on two pages and another on none. The
// id is what that order is taken from, since it is given out once, never
// changes, and no two Hosts share one.
//
// @Summary      One page of the Hosts, oldest first
// @Tags         hosts
// @Produce  json
// @Param   page  query  int  false  "The page, counted from 1. Below 1 is read as 1, and a page past the last one is answered with the last page"
// @Param   size  query  int  false  "How many rows a page holds"  Enums(10, 20, 30, 50, 100)
// @Param   q     query  string  false  "Only the Hosts whose address, user, description or SSH port holds this text, with ASCII letters matched in either case. % and _ are taken as written"
// @Param   ids   query  string  false  "Only the Hosts with these ids, written as positive whole numbers separated by commas, at most 1000 of them. ids named more than once is read as one list of every value it is named with, and the 1000 are counted over all of them, an id named twice counted twice. Every one of them that is registered is answered on one page, oldest first, with page and size left unread; an id that is not registered is left out. q narrows them as it narrows the list"
// @Success  200  {object}  models.Response{data=api.listPageOf{items=[]api.hostView}}
// @Failure  400  {object}  api.errorBody  "page is not a number, size is not one of the sizes taken, or ids is not a list of at most 1000 Host ids"
// @Router       /host [get]
func (h *Handler) ListHosts(c *echo.Context) error {
	ids, listed, refused := readListHostIDs(c)
	if refused != nil {
		return refused.answer(c)
	}
	if listed {
		return h.listHostsByID(c, ids)
	}

	page, refused := readListPage(c)
	if refused != nil {
		return badListPage(c, refused)
	}

	// The rows are counted by the database rather than read and measured here.
	// Reading every row to find out how many there are is the work the paging
	// is here to avoid.
	q := readListSearch(c)

	var total int64
	err := h.db.Model(&models.Host{}).Scopes(hostsMatching(q)).Count(&total).Error
	if err != nil {
		h.logger.Error("failed to count the Hosts", logid.HostCountFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostListFailed)
	}

	page = page.fitTo(total)

	var hosts []models.Host
	err = h.db.Scopes(hostsMatching(q)).Order("id").Limit(page.size).Offset(page.offset()).Find(&hosts).Error
	if err != nil {
		h.logger.Error("failed to fetch Hosts", logid.HostListFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostListFailed)
	}

	hostIDs := make([]uint, 0, len(hosts))
	for _, host := range hosts {
		hostIDs = append(hostIDs, host.ID)
	}

	routes, err := jumpRoutesOf(h.db, hostIDs)
	if err != nil {
		h.logger.Error("failed to fetch Hosts", logid.HostListFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostListFailed)
	}

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data: listPageOf{
			Items: hostViewsOf(hosts, routes, h.manager.SocksStatuses()),
			Total: total,
			Page:  page.number,
			Size:  page.size,
		},
	})
}

// maxListHostIDs is how many ids a list of Hosts may be asked for by. It is
// above what a screen can show at once, a page of the largest size with a full
// jump route on every row, and it keeps what one request makes the database
// bind well under what SQLite takes in one statement.
const maxListHostIDs = 1000

// readListHostIDs reads ids off the query string of the list of Hosts. listed
// is false when there is no ids or an empty one, which is the list as it was
// before the parameter was there. ids named more than once is every value it is
// named with, read as the one list they make joined by commas. An id named twice
// is read once, and the ids come back in ascending order.
//
// The entries are counted before they are read, so that a request that names
// too many is refused without every one of them being parsed.
func readListHostIDs(c *echo.Context) (ids []uint, listed bool, refused *refusal) {
	raw := strings.Join(c.QueryParams()["ids"], ",")
	if raw == "" {
		return nil, false, nil
	}

	invalid := refuse(http.StatusBadRequest, errHostListIDsInvalid,
		errorArgs{"max": strconv.Itoa(maxListHostIDs)})

	if strings.Count(raw, ",")+1 > maxListHostIDs {
		return nil, false, invalid
	}

	seen := make(map[uint]bool)

	for _, field := range strings.Split(raw, ",") {
		id, err := strconv.ParseUint(field, 10, 32)
		if err != nil || id == 0 {
			return nil, false, invalid
		}

		if !seen[uint(id)] {
			seen[uint(id)] = true
			ids = append(ids, uint(id))
		}
	}

	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	return ids, true, nil
}

// listHostsByID answers the Hosts of ids that are registered and match q, on
// one page. It is what a screen reads the Hosts by that it has to name and that
// are not on the page it shows, the jump Hosts of a route among them, so that
// however many there are they cost it one request.
func (h *Handler) listHostsByID(c *echo.Context, ids []uint) error {
	var hosts []models.Host
	err := h.db.Scopes(hostsMatching(readListSearch(c))).Where("id IN ?", ids).Order("id").Find(&hosts).Error
	if err != nil {
		h.logger.Error("failed to fetch Hosts", logid.HostListFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostListFailed)
	}

	hostIDs := make([]uint, 0, len(hosts))
	for _, host := range hosts {
		hostIDs = append(hostIDs, host.ID)
	}

	routes, err := jumpRoutesOf(h.db, hostIDs)
	if err != nil {
		h.logger.Error("failed to fetch Hosts", logid.HostListFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostListFailed)
	}

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data: listPageOf{
			Items: hostViewsOf(hosts, routes, h.manager.SocksStatuses()),
			Total: int64(len(hosts)),
			Page:  1,
			Size:  len(ids),
		},
	})
}

// @Summary      Read one Host
// @Tags         hosts
// @Produce  json
// @Param   id  path  int  true  "The id of the Host"
// @Success  200  {object}  models.Response{data=api.hostView}
// @Failure  404  {object}  api.errorBody  "No such Host"
// @Router       /host/{id} [get]
func (h *Handler) GetHost(c *echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		return failure(c, http.StatusBadRequest, errHostIDInvalid, errorArgs{"reason": err.Error()})
	}

	// A read that failed is told apart from a row that is not stored, because a
	// database that cannot be reached answered as "no such Host" sends whoever
	// is on call after the client rather than after the database. What went
	// wrong is written to the log alone: the answer would carry the query and
	// the driver of this server to anyone who may make the request, and the id
	// it is about is what the client sent in.
	var host models.Host
	err = h.db.First(&host, id).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return failure(c, http.StatusNotFound, errHostNotFound)
		}
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostFetchFailed)
	}

	route, err := jumpRouteOf(h.db, host.ID)
	if err != nil {
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostFetchFailed)
	}

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data:    hostViewOf(host, route, h.manager.SocksStatuses()),
	})
}

// @Summary      Update a Host
// @Description  Every field is optional; enabled false stops its tunnels.
// @Description  A SOCKS5 field left out keeps what is stored. socks_allowed_sources sent empty lets every address in; socks_bind_scope left empty keeps the stored scope. A Host stored with no scope keeps that only while its proxy runs before and after the change, and is stored on loopback otherwise.
// @Description  jump_host_ids replaces the jump route: left out or null keeps the stored route, and an empty list takes it away.
// @Description  account_password is the password of the account. It is asked for when the Host has no approved host key and carries a stored password or private key, and the request changes its address, its SSH port or its jump route; a value sent again as it is stored is not a change. Without it that request is refused with 400 under host.update.account_password.required, with one that does not open the account with 401 under host.update.account_password.wrong, and after too many of those with 429, on the counters the login uses.
// @Description  A change of the address, the SSH port or the jump route empties pending_host_key_fingerprint in the same write, because the key waiting was presented at the old ones.
// @Tags         hosts
// @Accept   json
// @Produce  json
// @Security  CSRFToken
// @Param   id    path  int  true  "The id of the Host"
// @Param   body  body  models.UpdateHostRequest  true  "The fields to change"
// @Success  200  {object}  models.Response{data=api.hostView}  "The Host as the change left it. A token made without the read scope is answered with data holding the id alone"
// @Failure  400  {object}  api.errorBody  "The body is refused, carries the old name ip in place of address, the jump route names a Host that is not registered, the Host itself, one Host twice or is longer than 8, or account_password is empty where it is asked for"
// @Failure  401  {object}  api.errorBody  "account_password does not open this account"
// @Failure  404  {object}  api.errorBody  "No such Host"
// @Failure  409  {object}  api.errorBody  "The address or the SSH port is changed to the two another Host is registered on, the addresses compared without regard to case or to how an IP address is written, or the SOCKS5 proxy is switched on or moved to the port of this server, of the SOCKS5 proxy of another Host or of a local forward. A token made without the read scope is told the Host that opens the port by its id alone, in error_args.host"
// @Failure  429  {object}  api.errorBody  "Too many passwords that do not open this account were tried. Retry-After says when to try again"
// @Router       /host/{id} [put]
func (h *Handler) UpdateHost(c *echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		return failure(c, http.StatusBadRequest, errHostIDInvalid, errorArgs{"reason": err.Error()})
	}

	refusedField := renamedFieldRefused(c, "ip", "address")
	if refusedField != nil {
		return refusedField.answer(c)
	}

	var req models.UpdateHostRequest
	err = c.Bind(&req)
	if err != nil {
		return unreadableBody(err).answer(c)
	}

	err = c.Validate(&req)
	if err != nil {
		return failure(c, http.StatusBadRequest, errRequestValidationFailed, errorArgs{"reason": err.Error()})
	}

	// The password of the account is checked here, before the transaction is
	// opened, for the reason ApproveHostKey states at length: the database is
	// run on a single connection, accountPasswordRefused reads the account
	// through the default handle, and inside the transaction that read would
	// wait forever for the connection this request is holding. The row and the
	// route read here are read for no other reason than to find out whether
	// the password has to be asked for; what is written is decided on the row
	// read again inside the transaction. A request that names none of the
	// three fields a move is made of reads nothing here.
	passwordWasChecked := false

	if req.Address != "" || req.Port != nil || req.JumpHostIDs != nil {
		var refused *refusal

		passwordWasChecked, refused = h.hostMovePasswordRefused(c, uint(id), &req)
		if refused != nil {
			return refused.answer(c)
		}
	}

	// A new key is parsed and sealed before the transaction, as CreateHost
	// does. Parsing a key under a passphrase runs its key derivation, which
	// takes from a tenth of a second to seconds, and the pool holds a single
	// connection: inside the transaction that time would stop every other
	// query of the process, the reconcile pass and the status reads included.
	newKey := strings.TrimSpace(req.PrivateKey) != ""
	privateKey, keyPassphrase := "", ""

	if newKey {
		privateKey, keyPassphrase, err = h.sealPrivateKey(req.PrivateKey, req.KeyPassphrase)
		if err != nil {
			return h.keyRefused(c, err, errHostUpdateKeyRefused)
		}
	} else if req.KeyPassphrase != "" {
		return failure(c, http.StatusBadRequest, errHostUpdatePassphraseAlone)
	}

	tx := h.db.Begin()
	err = tx.Error
	if err != nil {
		h.logger.Error("failed to start the transaction", logid.DatabaseTransactionStartFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionBeginFailed)
	}
	defer rollbackUnlessDone(tx)

	// Read inside the transaction for the reason storedAPIPort gives, and only
	// for a request that may open a SOCKS5 proxy on another port.
	apiPort := 0

	if req.SocksEnabled != nil || req.SocksPort != nil {
		apiPort, err = storedAPIPort(tx)
		if err != nil {
			tx.Rollback()
			h.logger.Error("failed to read the settings", logid.SettingsReadFailed.Field(), zap.Error(err))
			return failure(c, http.StatusInternalServerError, errSettingsReadFailed)
		}
	}

	// The row is read inside the transaction, because what is written below is
	// the row that is read here with a few fields replaced. Two requests on the
	// same Host would otherwise both read the old row, and the write that lands
	// second would put back the fields the first one changed.
	//
	// What keeps the two apart is the single database connection that
	// database.NewDatabase opens. SQLite takes one writer at a time, so the
	// pool holds the second transaction until the first has committed, and the
	// read below it sees what the first one wrote. SELECT ... FOR UPDATE used
	// to stand here, but gorm leaves that clause out of SQLite SQL without a
	// word and without an error, so it guarded nothing.
	var host models.Host
	err = tx.First(&host, id).Error
	if err != nil {
		tx.Rollback()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return failure(c, http.StatusNotFound, errHostNotFound)
		}
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostFetchFailed)
	}

	// The row the password was decided on was read before the transaction,
	// and a Host that has since lost its trusted key or gained a login, or
	// whose route has moved under the request, is a Host whose move would go
	// through a check that was never made. It is refused under the code of a
	// missing password, because that is what the client has to do about it:
	// send one.
	if !passwordWasChecked {
		needed, err := hostMoveNeedsPassword(tx, host, &req)
		if err != nil {
			tx.Rollback()
			h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
			return failure(c, http.StatusInternalServerError, errHostFetchFailed)
		}
		if needed {
			tx.Rollback()
			return failure(c, http.StatusBadRequest, errHostUpdateAccountPasswordRequired)
		}
	}

	// A key waiting for approval is the one a server presented at the address,
	// the port and the route the Host had then, and it says nothing about
	// whatever answers at the ones it is moved to. Left in place it would be
	// put on the screen as the question about the new server, and approved
	// there on the session alone, so the move takes it away in the same write
	// and the first connection made on the new path writes down what it is
	// shown.
	moved, err := changeMovesHost(tx, host, &req)
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostFetchFailed)
	}
	if moved {
		host.PendingHostKey = ""
	}

	if req.Address != "" {
		host.Address = req.Address
	}
	if req.Port != nil {
		host.Port = *req.Port
	}
	if req.User != "" {
		host.User = req.User
	}
	if req.Password != "" {
		password, err := h.cipher.Encrypt(req.Password)
		if err != nil {
			tx.Rollback()
			h.logger.Error("failed to encrypt the password of the Host", logid.HostPasswordEncryptFailed.Field(), zap.Error(err))
			return failure(c, http.StatusInternalServerError, errHostPasswordEncryptFailed)
		}
		host.Password = password
	}
	// An empty key box keeps the key that is stored, the way an empty password
	// box keeps the password. A key that is sent replaces both halves at once,
	// because the two were checked as a pair: a new key left beside the
	// passphrase of the old one is a pair nothing checked.
	if newKey {
		host.PrivateKey = privateKey
		host.KeyPassphrase = keyPassphrase
	}
	if req.Description != "" {
		host.Description = req.Description
	}
	if req.Enabled != nil {
		host.Enabled = *req.Enabled
	}

	socksBefore := host.SocksRuns()
	portBefore := host.SocksPort

	if req.SocksEnabled != nil {
		host.SocksEnabled = *req.SocksEnabled
	}
	if req.SocksPort != nil {
		host.SocksPort = *req.SocksPort
	}
	if req.SocksBindScope != "" {
		host.SocksBindScope = req.SocksBindScope
	}
	if req.SocksAllowedSources != nil {
		host.SocksAllowedSources = *req.SocksAllowedSources
	}

	// A Host stored with no scope keeps it only while its proxy runs on both
	// sides of the change, which is the proxy that has been open on the
	// wildcard. Any other is written down as loopback, the scope SocksScope
	// reads it as, so that switching a proxy on that nobody gave a scope does
	// not open it to every machine that reaches this one.
	if host.SocksBindScope == "" && !(socksBefore && host.SocksRuns()) {
		host.SocksBindScope = models.BindScopeLoopback
	}

	refused := checkSocks(&host)
	if refused != nil {
		tx.Rollback()
		return refused.answer(c)
	}

	// The port is held to the rest of the machine only when this change is
	// what opens it, so that a change of another field is not refused over a
	// port that is stored already.
	if host.SocksEnabled && (!socksBefore || host.SocksPort != portBefore) {
		refused, err = socksPortRefused(tx, host.ID, host.SocksPort, apiPort, h.runningAPIPort,
			tokenLacksScope(c, TokenScopeRead))
		if err != nil {
			tx.Rollback()
			h.logger.Error("failed to fetch Hosts", logid.HostListFetchFailed.Field(),
				zap.Error(err), zap.Int("socks_port", host.SocksPort))
			return failure(c, http.StatusInternalServerError, errHostUpdateFailed)
		}
		if refused != nil {
			tx.Rollback()
			return refused.answer(c)
		}
	}

	if req.JumpHostIDs != nil {
		refused, err = jumpRouteRefused(tx, host.ID, *req.JumpHostIDs)
		if err != nil {
			tx.Rollback()
			h.logger.Error("failed to fetch Hosts", logid.HostListFetchFailed.Field(), zap.Error(err))
			return failure(c, http.StatusInternalServerError, errHostUpdateFailed)
		}
		if refused != nil {
			tx.Rollback()
			return refused.answer(c)
		}
	}

	refused, err = hostAddressRefused(tx, host.ID, host.Address, host.Port)
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to fetch Hosts", logid.HostListFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostUpdateFailed)
	}
	if refused != nil {
		tx.Rollback()
		return refused.answer(c)
	}

	err = tx.Save(&host).Error
	if err != nil {
		refused = hostWriteRefused(tx, err, host.ID, host.Address, host.Port)
		tx.Rollback()
		if refused != nil {
			return refused.answer(c)
		}
		h.logger.Error("failed to update Host", logid.HostUpdateFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostUpdateFailed)
	}

	if req.JumpHostIDs != nil {
		err = writeJumpRoute(tx, host.ID, *req.JumpHostIDs)
		if err != nil {
			tx.Rollback()
			h.logger.Error("failed to update Host", logid.HostUpdateFailed.Field(), zap.Error(err))
			return failure(c, http.StatusInternalServerError, errHostUpdateFailed)
		}
	}

	route, err := jumpRouteOf(tx, host.ID)
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostFetchFailed)
	}

	err = tx.Commit().Error
	if err != nil {
		h.logger.Error("failed to commit the transaction", logid.DatabaseTransactionCommitFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionCommitFailed)
	}

	h.manager.WakeReconcile()

	return answerChange(c, http.StatusOK, hostViewOf(host, route, h.manager.SocksStatuses()),
		changedRow{ID: host.ID})
}

// hostMovePasswordRefused reads the Host a change is about and, where the
// change moves it the way hostMoveNeedsPassword describes, checks the password
// of the account the change carries. It answers whether the password was
// checked, and what to refuse the change with, or nil to go on. A Host that is
// not there at all is left to the read inside the transaction, which is what
// answers with the not found.
//
// It reads through the default handle and is not to be called from inside a
// transaction, for the reason accountPasswordRefused gives.
func (h *Handler) hostMovePasswordRefused(c *echo.Context, id uint,
	req *models.UpdateHostRequest) (bool, *refusal) {
	var current models.Host

	err := h.db.First(&current, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return false, refuse(http.StatusInternalServerError, errHostFetchFailed)
	}

	needed, err := hostMoveNeedsPassword(h.db, current, req)
	if err != nil {
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return false, refuse(http.StatusInternalServerError, errHostFetchFailed)
	}
	if !needed {
		return false, nil
	}

	// An empty box is refused ahead of the check, so that a save with nothing
	// typed is not counted as a guess, and under a code of its own, which is
	// what the screen opens the box on.
	if req.AccountPassword == "" {
		return false, refuse(http.StatusBadRequest, errHostUpdateAccountPasswordRequired)
	}

	refused := accountPasswordRefused(c, h.db, h.logger, req.AccountPassword, errHostUpdateAccountPasswordWrong)
	if refused != nil {
		// Written down for the reason the refused host key approval is: the
		// move is what would hand the stored login to another server, and
		// somebody working through a session that is not theirs leaves nothing
		// else behind. The password that was sent is on no line of it.
		if refused.code == errHostUpdateAccountPasswordWrong {
			h.logger.Warn("a change of the address, the SSH port or the jump route of a Host that trusts "+
				"no host key yet was refused: the password does not open the account",
				logid.HostUpdateAccountPasswordWrong.Field(), zap.Uint("host_id", current.ID))
		}

		return false, refused
	}

	return true, nil
}

// hostMoveNeedsPassword reports whether a change of host has to carry the
// password of the account. db is what the jump route is read through: the
// default handle before the transaction, and the transaction inside it.
//
// It is asked for where the change sends the stored login somewhere it was not
// being sent: the address, the SSH port or the jump route changes, on a Host
// that carries a password or a private key and has no approved host key. Such
// a Host is approved on the session alone the first time a server presents a
// key (ApproveHostKey says why), so a session that could move it could point
// it at a server of its own, approve that server's key and have the tunnel log
// in to it with the stored password. A jump host is on the path the login
// travels and can answer in place of the Host, so the route is the same as the
// address. A Host that trusts a key is not asked: the key stays when it is
// moved, and the server at the end of the new path has to present it. A Host
// with no login has nothing to send. What counts as a move is what changeMovesHost
// reads it as.
func hostMoveNeedsPassword(db *gorm.DB, host models.Host, req *models.UpdateHostRequest) (bool, error) {
	if host.HostKey != "" || (host.Password == "" && host.PrivateKey == "") {
		return false, nil
	}

	return changeMovesHost(db, host, req)
}

// changeMovesHost reports whether a change of host sends the connections of the
// Host somewhere they were not going: the address, the SSH port or the jump
// route changes. db is what the jump route is read through, as for
// hostMoveNeedsPassword.
//
// A value sent as it is stored is no change, so that a form that sends every
// field back does not ask for the password on a change of the description.
// The address is compared as it was typed and not as hostAddressKey reads it,
// because a name with and without its trailing dot can resolve to different
// machines.
func changeMovesHost(db *gorm.DB, host models.Host, req *models.UpdateHostRequest) (bool, error) {
	if req.Address != "" && req.Address != host.Address {
		return true, nil
	}

	if req.Port != nil && *req.Port != host.Port {
		return true, nil
	}

	if req.JumpHostIDs == nil {
		return false, nil
	}

	route, err := jumpRouteOf(db, host.ID)
	if err != nil {
		return false, err
	}

	return !slices.Equal(route, *req.JumpHostIDs), nil
}

// @Summary      Delete a Host, and the assignments naming it
// @Description  A Host that is on the jump route of another Host is not deleted. The refusal names those Hosts in error_args and carries them as data.
// @Tags         hosts
// @Produce  json
// @Security  CSRFToken
// @Param   id  path  int  true  "The id of the Host"
// @Success  200  {object}  models.Response{data=string}
// @Failure  404  {object}  api.errorBody  "No such Host"
// @Failure  409  {object}  api.errorBody{data=[]api.jumpUser}  "The Host is on the jump route of other Hosts. A token made without the read scope is told those Hosts by their ids alone: error_args.host_ids carries the ids, error_args.hosts a phrase in place of their addresses, named by error_args.hosts_code, and address and port of data are empty"
// @Router       /host/{id} [delete]
func (h *Handler) DeleteHost(c *echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		return failure(c, http.StatusBadRequest, errHostIDInvalid, errorArgs{"reason": err.Error()})
	}

	tx := h.db.Begin()
	err = tx.Error
	if err != nil {
		h.logger.Error("failed to start the transaction", logid.DatabaseTransactionStartFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionBeginFailed)
	}
	defer rollbackUnlessDone(tx)

	// Read inside the transaction as in UpdateHost, so that the answer and the
	// delete agree: an update of the same Host either lands before the read,
	// and is deleted with the row, or waits for the pool and finds the row gone.
	var host models.Host
	err = tx.First(&host, id).Error
	if err != nil {
		tx.Rollback()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return failure(c, http.StatusNotFound, errHostNotFound)
		}
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostFetchFailed)
	}

	users, err := jumpUsersOf(tx, host.ID)
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to fetch Hosts", logid.HostListFetchFailed.Field(), zap.Error(err), zap.Uint64("host_id", id))
		return failure(c, http.StatusInternalServerError, errHostDeleteFailed)
	}
	if len(users) > 0 {
		tx.Rollback()
		return jumpUsersRefusal(users, tokenLacksScope(c, TokenScopeRead)).answer(c)
	}

	err = tx.Delete(&host).Error
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to delete Host", logid.HostDeleteFailed.Field(), zap.Error(err), zap.Uint64("host_id", id))
		return failure(c, http.StatusInternalServerError, errHostDeleteFailed)
	}

	// The assignments of this Host go with it, in the same transaction as the
	// row itself: half of the two left behind would be an assignment naming a
	// Host that is gone. A reconcile pass passes such a row over, so no tunnel
	// comes of it, but the next Host to be given this identifier would inherit
	// the service ports of the one that was deleted.
	err = tx.Where("host_id = ?", host.ID).Delete(&models.HostServicePort{}).Error
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to delete the service port assignments of a Host",
			logid.HostServicePortAssignmentsDeleteFailed.Field(),
			zap.Error(err), zap.Uint64("host_id", id))
		return failure(c, http.StatusInternalServerError, errHostDeleteFailed)
	}

	// The local forwards of this Host go with it for the same reason. The
	// line carries HostDeleteFailed rather than an identifier of its own, since
	// the Host is what failed to be deleted and the rollback leaves it stored.
	err = tx.Where("host_id = ?", host.ID).Delete(&models.LocalForward{}).Error
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to delete Host", logid.HostDeleteFailed.Field(), zap.Error(err), zap.Uint64("host_id", id))
		return failure(c, http.StatusInternalServerError, errHostDeleteFailed)
	}

	err = tx.Where("host_id = ?", host.ID).Delete(&models.HostJump{}).Error
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to delete Host", logid.HostDeleteFailed.Field(), zap.Error(err), zap.Uint64("host_id", id))
		return failure(c, http.StatusInternalServerError, errHostDeleteFailed)
	}

	err = tx.Commit().Error
	if err != nil {
		h.logger.Error("failed to commit the transaction", logid.DatabaseTransactionCommitFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionCommitFailed)
	}

	h.manager.WakeReconcile()

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data:    "Host deleted successfully",
	})
}

// servicePortRefused refuses the service address, service port and local port
// a service port is being given when another service port holds them already.
// self is the service port being updated, and zero for one being registered.
// The service addresses are compared as hostAddressKey writes them, which the
// unique index of the two columns does not, so every service port on the
// service port is read, in one read, and compared here. The local port is held
// to the unique index of its own column. What this turns into a refusal naming
// the service port that holds them is what the write would otherwise either
// fail on as a database error or store twice.
//
// A non-nil error is a failed read, as it is for hostAddressRefused.
func servicePortRefused(tx *gorm.DB, self uint, address string, port int, localPort int) (*refusal, error) {
	var onPort []models.ServicePort

	err := tx.Select("id", "service_address").Where("service_port = ? AND id <> ?", port, self).
		Order("id").Find(&onPort).Error
	if err != nil {
		return nil, err
	}

	key := hostAddressKey(address)
	for _, holder := range onPort {
		if hostAddressKey(holder.ServiceAddress) != key {
			continue
		}

		return refuse(http.StatusConflict, errServicePortAddressTaken, errorArgs{
			"service_address": address,
			"service_port":    strconv.Itoa(port),
			"service_port_id": strconv.FormatUint(uint64(holder.ID), 10),
		}), nil
	}

	var onLocalPort []models.ServicePort

	err = tx.Select("id").Where("local_port = ? AND id <> ?", localPort, self).
		Order("id").Limit(1).Find(&onLocalPort).Error
	if err != nil {
		return nil, err
	}

	if len(onLocalPort) > 0 {
		return refuse(http.StatusConflict, errServicePortLocalPortTaken, errorArgs{
			"local_port":      strconv.Itoa(localPort),
			"service_port_id": strconv.FormatUint(uint64(onLocalPort[0].ID), 10),
		}), nil
	}

	return nil, nil
}

// servicePortWriteRefused is hostWriteRefused for a service port: a write that
// failed on the unique index of the service address and service port, or on
// that of the local port, is answered with the refusal servicePortRefused
// gives. Any other failure, or one after which no service port holds them, is
// handed back as nil.
func servicePortWriteRefused(tx *gorm.DB, writeErr error, sp *models.ServicePort) *refusal {
	translator, ok := tx.Dialector.(gorm.ErrorTranslator)
	if !ok || !errors.Is(translator.Translate(writeErr), gorm.ErrDuplicatedKey) {
		return nil
	}

	refused, err := servicePortRefused(tx, sp.ID, sp.ServiceAddress, sp.ServicePort, sp.LocalPort)
	if err != nil {
		return nil
	}

	return refused
}

// @Summary      Register a service port
// @Description  assign_to_all_hosts is optional: left out, every stored Host is given it, and sent as false it is registered carried by none.
// @Description  bind_scope is what the assignments it makes are opened to: loopback, wildcard, or left out for the wildcard.
// @Tags         service ports
// @Accept   json
// @Produce  json
// @Security  CSRFToken
// @Param   body  body  models.CreateServicePortRequest  true  "The service port to register"
// @Success  201  {object}  models.Response{data=models.ServicePort}  "The service port as registered. A token made without the read scope is answered with data holding the id alone"
// @Failure  400  {object}  api.errorBody  "The body is refused, or carries the old name service_ip in place of service_address"
// @Failure  409  {object}  api.errorBody  "Another service port is registered on the service address and service port, the addresses compared without regard to case or to how an IP address is written, or on the local port"
// @Router       /service-port [post]
func (h *Handler) CreateServicePort(c *echo.Context) error {
	refusedField := renamedFieldRefused(c, "service_ip", "service_address")
	if refusedField != nil {
		return refusedField.answer(c)
	}

	var req models.CreateServicePortRequest
	err := c.Bind(&req)
	if err != nil {
		return unreadableBody(err).answer(c)
	}

	err = c.Validate(&req)
	if err != nil {
		return failure(c, http.StatusBadRequest, errRequestValidationFailed, errorArgs{"reason": err.Error()})
	}

	sp := &models.ServicePort{
		ServiceAddress: req.ServiceAddress,
		ServicePort:    req.ServicePort,
		LocalPort:      req.LocalPort,
		Description:    req.Description,
	}

	tx := h.db.Begin()
	err = tx.Error
	if err != nil {
		h.logger.Error("failed to start the transaction", logid.DatabaseTransactionStartFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionBeginFailed)
	}
	defer rollbackUnlessDone(tx)

	refused, err := servicePortRefused(tx, 0, sp.ServiceAddress, sp.ServicePort, sp.LocalPort)
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to fetch service ports", logid.ServicePortListFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errServicePortCreateFailed)
	}
	if refused != nil {
		tx.Rollback()
		return refused.answer(c)
	}

	err = tx.Create(sp).Error
	if err != nil {
		refused = servicePortWriteRefused(tx, err, sp)
		tx.Rollback()
		if refused != nil {
			return refused.answer(c)
		}
		h.logger.Error("failed to create service port", logid.ServicePortCreateFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errServicePortCreateFailed)
	}

	// The other half of what CreateHost does, and in the transaction that wrote
	// the row for the same reason: a service port stored with no Host carrying
	// it is one nothing forwards.
	//
	// A Host that is disabled is assigned it too. Which Hosts run tunnels is
	// decided where they are reconciled, and a Host skipped here would come
	// back from being enabled without this service port.
	if wantsAssignments(req.AssignToAllHosts) {
		var hostIDs []uint

		err = tx.Model(&models.Host{}).Pluck("id", &hostIDs).Error
		if err != nil {
			tx.Rollback()
			h.logger.Error("failed to read the Hosts to assign a new service port to",
				logid.ServicePortHostsReadFailed.Field(),
				zap.Error(err))
			return failure(c, http.StatusInternalServerError, errServicePortCreateHostsRead)
		}

		// The batch is opened to what the request asked for, as the batch a
		// registration makes is. The two words name the same pair of addresses
		// on every Host, which is what lets one answer stand for assignments
		// spread over all of them.
		for _, hostID := range hostIDs {
			err = tx.Create(&models.HostServicePort{HostID: hostID, SPID: sp.ID, BindScope: req.BindScope,
				Enabled: true}).Error
			if err != nil {
				tx.Rollback()
				h.logger.Error("failed to assign a new service port to a Host",
					logid.ServicePortHostAssignFailed.Field(),
					zap.Error(err), zap.Uint("host_id", hostID), zap.Uint("service_port_id", sp.ID))
				return failure(c, http.StatusInternalServerError, errServicePortCreateHostsStore)
			}
		}
	}

	err = tx.Commit().Error
	if err != nil {
		h.logger.Error("failed to commit the transaction", logid.DatabaseTransactionCommitFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionCommitFailed)
	}

	// The row is stored, which is what the answer reports. Whether a tunnel can
	// be built for it is answered by the status of the tunnels, not here.
	h.manager.WakeReconcile()

	return answerChange(c, http.StatusCreated, sp, changedRow{ID: sp.ID})
}

// ListServicePorts answers one page of the service ports, ordered by id for the
// reason ListHosts is.
//
// @Summary      One page of the service ports, oldest first
// @Tags         service ports
// @Produce  json
// @Param   page  query  int  false  "The page, counted from 1. Below 1 is read as 1, and a page past the last one is answered with the last page"
// @Param   size  query  int  false  "How many rows a page holds"  Enums(10, 20, 30, 50, 100)
// @Param   q     query  string  false  "Only the service ports whose service address, service port, local port or description holds this text, with ASCII letters matched in either case. % and _ are taken as written"
// @Success  200  {object}  models.Response{data=api.listPageOf{items=[]models.ServicePort}}
// @Failure  400  {object}  api.errorBody  "page is not a number, or size is not one of the sizes taken"
// @Router       /service-port [get]
func (h *Handler) ListServicePorts(c *echo.Context) error {
	page, refused := readListPage(c)
	if refused != nil {
		return badListPage(c, refused)
	}

	q := readListSearch(c)

	var total int64
	err := h.db.Model(&models.ServicePort{}).Scopes(servicePortsMatching(q)).Count(&total).Error
	if err != nil {
		h.logger.Error("failed to count the service ports", logid.ServicePortCountFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errServicePortListFailed)
	}

	page = page.fitTo(total)

	var sps []models.ServicePort
	err = h.db.Scopes(servicePortsMatching(q)).Order("id").Limit(page.size).Offset(page.offset()).Find(&sps).Error
	if err != nil {
		h.logger.Error("failed to fetch service ports", logid.ServicePortListFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errServicePortListFailed)
	}

	if sps == nil {
		sps = []models.ServicePort{}
	}

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data: listPageOf{
			Items: sps,
			Total: total,
			Page:  page.number,
			Size:  page.size,
		},
	})
}

// @Summary      Read one service port
// @Tags         service ports
// @Produce  json
// @Param   id  path  int  true  "The id of the service port"
// @Success  200  {object}  models.Response{data=models.ServicePort}
// @Failure  404  {object}  api.errorBody  "No such service port"
// @Router       /service-port/{id} [get]
func (h *Handler) GetServicePort(c *echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		return failure(c, http.StatusBadRequest, errServicePortIDInvalid, errorArgs{"reason": err.Error()})
	}

	var sp models.ServicePort
	err = h.db.First(&sp, id).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return failure(c, http.StatusNotFound, errServicePortNotFound)
		}
		h.logger.Error("failed to fetch service port", logid.ServicePortFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errServicePortFetchFailed)
	}

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data:    sp,
	})
}

// @Summary      Update a service port
// @Description  service_address, service_port and local_port are all required. service_address is a host name or an IP address, resolved on the Tunnel Manager server each time a connection is forwarded.
// @Tags         service ports
// @Accept   json
// @Produce  json
// @Security  CSRFToken
// @Param   id    path  int  true  "The id of the service port"
// @Param   body  body  models.CreateServicePortRequest  true  "The service port as it should stand"
// @Success  200  {object}  models.Response{data=models.ServicePort}  "The service port as the change left it. A token made without the read scope is answered with data holding the id alone"
// @Failure  400  {object}  api.errorBody  "The body is refused, or carries the old name service_ip in place of service_address"
// @Failure  404  {object}  api.errorBody  "No such service port"
// @Failure  409  {object}  api.errorBody  "Another service port is registered on the service address and service port, the addresses compared without regard to case or to how an IP address is written, or on the local port"
// @Router       /service-port/{id} [put]
func (h *Handler) UpdateServicePort(c *echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		return failure(c, http.StatusBadRequest, errServicePortIDInvalid, errorArgs{"reason": err.Error()})
	}

	refusedField := renamedFieldRefused(c, "service_ip", "service_address")
	if refusedField != nil {
		return refusedField.answer(c)
	}

	// The body is read before the transaction is opened, because reading it
	// waits on the client and the lock taken below is held until the commit.
	var req models.CreateServicePortRequest
	err = c.Bind(&req)
	if err != nil {
		return unreadableBody(err).answer(c)
	}

	err = c.Validate(&req)
	if err != nil {
		return failure(c, http.StatusBadRequest, errRequestValidationFailed, errorArgs{"reason": err.Error()})
	}

	tx := h.db.Begin()
	err = tx.Error
	if err != nil {
		h.logger.Error("failed to start the transaction", logid.DatabaseTransactionStartFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionBeginFailed)
	}
	defer rollbackUnlessDone(tx)

	// Read inside the transaction for the reason UpdateHost is: the write below
	// carries the fields this read brought in.
	var sp models.ServicePort
	err = tx.First(&sp, id).Error
	if err != nil {
		tx.Rollback()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return failure(c, http.StatusNotFound, errServicePortNotFound)
		}
		h.logger.Error("failed to fetch service port", logid.ServicePortFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errServicePortFetchFailed)
	}

	sp.ServiceAddress = req.ServiceAddress
	sp.ServicePort = req.ServicePort
	sp.LocalPort = req.LocalPort
	sp.Description = req.Description

	refused, err := servicePortRefused(tx, sp.ID, sp.ServiceAddress, sp.ServicePort, sp.LocalPort)
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to fetch service ports", logid.ServicePortListFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errServicePortUpdateFailed)
	}
	if refused != nil {
		tx.Rollback()
		return refused.answer(c)
	}

	err = tx.Save(&sp).Error
	if err != nil {
		refused = servicePortWriteRefused(tx, err, &sp)
		tx.Rollback()
		if refused != nil {
			return refused.answer(c)
		}
		h.logger.Error("failed to update service port", logid.ServicePortUpdateFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errServicePortUpdateFailed)
	}

	err = tx.Commit().Error
	if err != nil {
		h.logger.Error("failed to commit the transaction", logid.DatabaseTransactionCommitFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionCommitFailed)
	}

	h.manager.WakeReconcile()

	return answerChange(c, http.StatusOK, sp, changedRow{ID: sp.ID})
}

// @Summary      Delete a service port, and the assignments naming it
// @Tags         service ports
// @Produce  json
// @Security  CSRFToken
// @Param   id  path  int  true  "The id of the service port"
// @Success  200  {object}  models.Response{data=string}
// @Failure  404  {object}  api.errorBody  "No such service port"
// @Router       /service-port/{id} [delete]
func (h *Handler) DeleteServicePort(c *echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		return failure(c, http.StatusBadRequest, errServicePortIDInvalid, errorArgs{"reason": err.Error()})
	}

	tx := h.db.Begin()
	err = tx.Error
	if err != nil {
		h.logger.Error("failed to start the transaction", logid.DatabaseTransactionStartFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionBeginFailed)
	}
	defer rollbackUnlessDone(tx)

	// Read inside the transaction as in DeleteHost, so that an update of the
	// same service port and this delete do not both act on the row they read.
	var sp models.ServicePort
	err = tx.First(&sp, id).Error
	if err != nil {
		tx.Rollback()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return failure(c, http.StatusNotFound, errServicePortNotFound)
		}
		h.logger.Error("failed to fetch service port", logid.ServicePortFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errServicePortFetchFailed)
	}

	err = tx.Delete(&sp).Error
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to delete service port",
			logid.ServicePortDeleteFailed.Field(),
			zap.Error(err),
			zap.Uint64("service_port_id", id))
		return failure(c, http.StatusInternalServerError, errServicePortDeleteFailed)
	}

	// The assignments of this service port go with it, as in DeleteHost: a row
	// naming a service port that is gone builds no tunnel and would hand this
	// identifier, once it is given out again, to every Host that carried the
	// old one.
	err = tx.Where("sp_id = ?", sp.ID).Delete(&models.HostServicePort{}).Error
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to delete the Host assignments of a service port",
			logid.ServicePortHostAssignmentsDeleteFailed.Field(),
			zap.Error(err), zap.Uint64("service_port_id", id))
		return failure(c, http.StatusInternalServerError, errServicePortDeleteFailed)
	}

	err = tx.Commit().Error
	if err != nil {
		h.logger.Error("failed to commit the transaction", logid.DatabaseTransactionCommitFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionCommitFailed)
	}

	h.manager.WakeReconcile()

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data:    "Service port deleted successfully",
	})
}

// hostServicePortItem is one row of the list the assignment screen of a Host
// draws: a service port, with whether this Host is assigned to carry it. The
// service ports that are not assigned are carried as well, because a list of
// the assigned ones alone leaves the screen with nothing to offer as the next
// assignment.
type hostServicePortItem struct {
	models.ServicePort
	Assigned bool `json:"assigned"`
	// BindScope is what the assignment of this Host is opened to, and is the
	// empty value on a row the Host does not carry: the scope is held by the
	// assignment, so a service port that is not assigned has none. The empty
	// value is the wildcard wherever it is stored, which is what the row this
	// screen would make carries until something else is chosen.
	BindScope string `json:"bind_scope"`
	// Enabled is whether the tunnel of the assignment runs, and is false on a
	// row the Host does not carry, for the reason BindScope is empty there.
	// Assigned is what says whether the row is carried.
	Enabled bool `json:"enabled"`
}

// ListHostServicePorts answers one page of the service ports with the
// assignments of one Host laid over them.
//
// The page is taken over the service ports and not over the assignments, and
// ordered by id as ListServicePorts is, so that a row sits on the same page of
// both lists whether this Host carries it or not.
//
// @Summary      One page of the service ports, with assigned saying whether this Host carries each
// @Description  The page is taken over the service ports and not over the assignments, so a row sits on the same page of this list and of GET /api/service-port whether the Host carries it or not.
// @Description  bind_scope is what the assignment of this Host is opened to, and is empty on a row the Host does not carry.
// @Description  enabled is whether the tunnel of the assignment runs, and is false on a row the Host does not carry.
// @Tags         assignments
// @Produce  json
// @Param   page  query  int  false  "The page, counted from 1. Below 1 is read as 1, and a page past the last one is answered with the last page"
// @Param   size  query  int  false  "How many rows a page holds"  Enums(10, 20, 30, 50, 100)
// @Param   id  path  int  true  "The id of the Host"
// @Success  200  {object}  models.Response{data=api.listPageOf{items=[]api.hostServicePortItem}}
// @Failure  400  {object}  api.errorBody  "page is not a number, or size is not one of the sizes taken"
// @Failure  404  {object}  api.errorBody  "No such Host"
// @Router       /host/{id}/service-port [get]
func (h *Handler) ListHostServicePorts(c *echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		return failure(c, http.StatusBadRequest, errHostIDInvalid, errorArgs{"reason": err.Error()})
	}

	page, refused := readListPage(c)
	if refused != nil {
		return badListPage(c, refused)
	}

	// The Host is read first, so that a request naming one that is not there is
	// answered as such. Without this read the answer would be every service
	// port with nothing assigned, which is what a Host that carries none looks
	// like, and the screen could not tell the two apart.
	var host models.Host
	err = h.db.First(&host, id).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return failure(c, http.StatusNotFound, errHostNotFound)
		}
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostFetchFailed)
	}

	var total int64
	err = h.db.Model(&models.ServicePort{}).Count(&total).Error
	if err != nil {
		h.logger.Error("failed to count the service ports", logid.ServicePortCountFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errServicePortListFailed)
	}

	page = page.fitTo(total)

	var sps []models.ServicePort
	err = h.db.Order("id").Limit(page.size).Offset(page.offset()).Find(&sps).Error
	if err != nil {
		h.logger.Error("failed to fetch service ports", logid.ServicePortListFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errServicePortListFailed)
	}

	// Only the assignments of the rows on this page are read. The table holds a
	// row per Host and service port, and the page says nothing about the ones
	// it does not carry, so reading the rest is work no answer is built from.
	ids := make([]uint, 0, len(sps))
	for _, sp := range sps {
		ids = append(ids, sp.ID)
	}

	// The whole row is read and not the identifier alone, because what an
	// assignment is opened to is on it and the screen draws that beside the
	// box. Whether the Host carries the service port is then whether the row
	// is there, which the scope cannot answer: the empty value is a scope a
	// stored assignment may hold.
	assigned := make(map[uint]models.HostServicePort, len(ids))
	if len(ids) > 0 {
		var rows []models.HostServicePort
		err = h.db.Where("host_id = ? AND sp_id IN ?", host.ID, ids).Find(&rows).Error
		if err != nil {
			h.logger.Error("failed to fetch the service port assignments of a Host",
				logid.HostServicePortAssignmentsFetchFailed.Field(),
				zap.Error(err), zap.Uint64("host_id", id))
			return failure(c, http.StatusInternalServerError, errServicePortListFailed)
		}

		for _, row := range rows {
			assigned[row.SPID] = row
		}
	}

	// An empty page is an array and not null, for the reason ListHosts says.
	items := make([]hostServicePortItem, 0, len(sps))
	for _, sp := range sps {
		row, carried := assigned[sp.ID]
		items = append(items, hostServicePortItem{
			ServicePort: sp,
			Assigned:    carried,
			BindScope:   row.BindScope,
			Enabled:     row.Enabled,
		})
	}

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data: listPageOf{
			Items: items,
			Total: total,
			Page:  page.number,
			Size:  page.size,
		},
	})
}

// servicePortHostItem is one row of the list the assignment panel of a service
// port draws: a Host, with whether it is assigned to carry this service port.
// It is the other direction of hostServicePortItem, and the Hosts that do not
// carry it are on the list for the same reason the service ports a Host does
// not carry are on that one.
//
// The Host is not the whole record the Host list answers with. The panel names
// a Host and ticks it, and the rest of what that list carries - the jump route,
// the host key, the SOCKS5 proxy - is read from other tables and would be work
// nothing on this panel is drawn from.
type servicePortHostItem struct {
	ID          uint   `json:"id"`
	Address     string `json:"address"`
	Port        int    `json:"port"`
	User        string `json:"user"`
	Description string `json:"description"`
	// HostEnabled is whether the Host itself is enabled. It is not called
	// enabled because that name is taken by the assignment, the way it is on
	// the list a Host opens, so a client reads the same field the same way on
	// both lists.
	HostEnabled bool `json:"host_enabled"`
	Assigned    bool `json:"assigned"`
	// BindScope and Enabled are the assignment of this Host, and are empty and
	// false on a row the Host does not carry, for the reasons they are on
	// hostServicePortItem.
	BindScope string `json:"bind_scope"`
	Enabled   bool   `json:"enabled"`
}

// ListServicePortHosts answers one page of the Hosts with the assignments of
// one service port laid over them.
//
// The page is taken over the Hosts and not over the assignments, and ordered by
// id as ListHosts is, so that a row sits on the same page of both lists whether
// it carries this service port or not.
//
// @Summary      One page of the Hosts, with assigned saying whether each carries this service port
// @Description  The page is taken over the Hosts and not over the assignments, so a row sits on the same page of this list and of GET /api/host whether the Host carries this service port or not.
// @Description  host_enabled is whether the Host is enabled. enabled is whether the tunnel of the assignment runs, as it is on GET /api/host/{id}/service-port, and is false on a row that does not carry this service port.
// @Description  bind_scope is what the assignment of the Host is opened to, and is empty on a row that does not carry this service port.
// @Description  The assignments are changed through PUT /api/host/{id}/service-port, one Host at a time.
// @Tags         assignments
// @Produce  json
// @Param   page  query  int  false  "The page, counted from 1. Below 1 is read as 1, and a page past the last one is answered with the last page"
// @Param   size  query  int  false  "How many rows a page holds"  Enums(10, 20, 30, 50, 100)
// @Param   id  path  int  true  "The id of the service port"
// @Success  200  {object}  models.Response{data=api.listPageOf{items=[]api.servicePortHostItem}}
// @Failure  400  {object}  api.errorBody  "page is not a number, or size is not one of the sizes taken"
// @Failure  404  {object}  api.errorBody  "No such service port"
// @Router       /service-port/{id}/host [get]
func (h *Handler) ListServicePortHosts(c *echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		return failure(c, http.StatusBadRequest, errServicePortIDInvalid, errorArgs{"reason": err.Error()})
	}

	page, refused := readListPage(c)
	if refused != nil {
		return badListPage(c, refused)
	}

	// The service port is read first, for the reason ListHostServicePorts
	// reads the Host: without it a service port that is not there would be
	// answered as every Host carrying nothing.
	var sp models.ServicePort
	err = h.db.First(&sp, id).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return failure(c, http.StatusNotFound, errServicePortNotFound)
		}
		h.logger.Error("failed to fetch service port", logid.ServicePortFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errServicePortFetchFailed)
	}

	var total int64
	err = h.db.Model(&models.Host{}).Count(&total).Error
	if err != nil {
		h.logger.Error("failed to count the Hosts", logid.HostCountFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostListFailed)
	}

	page = page.fitTo(total)

	var hosts []models.Host
	err = h.db.Order("id").Limit(page.size).Offset(page.offset()).Find(&hosts).Error
	if err != nil {
		h.logger.Error("failed to fetch Hosts", logid.HostListFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostListFailed)
	}

	// Only the assignments of the Hosts on this page are read, for the reason
	// ListHostServicePorts reads only those of its page.
	ids := make([]uint, 0, len(hosts))
	for _, host := range hosts {
		ids = append(ids, host.ID)
	}

	assigned := make(map[uint]models.HostServicePort, len(ids))
	if len(ids) > 0 {
		var rows []models.HostServicePort
		err = h.db.Where("sp_id = ? AND host_id IN ?", sp.ID, ids).Find(&rows).Error
		if err != nil {
			h.logger.Error("failed to fetch the Host assignments of a service port",
				logid.ServicePortHostAssignmentsFetchFailed.Field(),
				zap.Error(err), zap.Uint64("service_port_id", id))
			return failure(c, http.StatusInternalServerError, errHostListFailed)
		}

		for _, row := range rows {
			assigned[row.HostID] = row
		}
	}

	// An empty page is an array and not null, for the reason ListHosts says.
	items := make([]servicePortHostItem, 0, len(hosts))
	for _, host := range hosts {
		row, carried := assigned[host.ID]
		items = append(items, servicePortHostItem{
			ID:          host.ID,
			Address:     host.Address,
			Port:        host.Port,
			User:        host.User,
			Description: host.Description,
			HostEnabled: host.Enabled,
			Assigned:    carried,
			BindScope:   row.BindScope,
			Enabled:     row.Enabled,
		})
	}

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data: listPageOf{
			Items: items,
			Total: total,
			Page:  page.number,
			Size:  page.size,
		},
	})
}

// hostServicePortChange is the change a request makes to the assignments of one
// Host: the service ports to give it, and the ones to take away.
//
// It is a change and not the whole set of service ports the Host is to carry,
// and that is the point of the shape. The list it is made from is served a page
// at a time, so a screen holds one page and knows nothing of the rows on the
// pages it has not read. A whole set sent from there would name what is on that
// page alone, and every assignment outside it would be deleted by a request
// that was meant to tick one box. A change can only say what was touched.
type hostServicePortChange struct {
	Add    []uint `json:"add"`
	Remove []uint `json:"remove"`
	// BindScope is what the assignments this change writes are opened to, and
	// what the ones named in Rescope are moved to. An empty value is the
	// wildcard, the way it is on the column itself, so a client written before
	// the field existed writes what it always wrote.
	BindScope string `json:"bind_scope" validate:"omitempty,oneof=loopback wildcard"`
	// Rescope names the assignments to move to BindScope, which is how one is
	// changed without being taken away and put back: an identifier on its own
	// is the row edited by itself, and several of them are the scope applied
	// to everything that was ticked.
	//
	// It is a list of its own rather than Add doing the moving, because Add
	// leaves an assignment that is already there exactly as it is. Read the
	// other way, a client that ticks a box which was ticked already, or one
	// written before any of this existed, would widen to the wildcard an
	// assignment somebody had pinned to loopback, and a reach given away by a
	// request that did not mention it is the one thing this must not do.
	//
	// An identifier here that the Host does not carry moves nothing, the way
	// Remove takes no row that is not there. What the answer reports is rows
	// and not identifiers.
	Rescope []uint `json:"rescope"`
	// Enabled is whether the assignments this change writes run, and what the
	// ones named in Switch are switched to. It is a pointer for the reason
	// CreateHostRequest.Enabled is: a change that leaves it out writes its
	// assignments switched on and switches nothing, so a client written before
	// the field existed writes what it always wrote.
	Enabled *bool `json:"enabled"`
	// Switch names the assignments to switch to Enabled, which is how one is
	// paused or brought back without being taken away and put back. It is a
	// list of its own for the reason Rescope is: Add leaves an assignment that
	// is already there as it is, so a box ticked twice does not start a
	// tunnel somebody paused.
	//
	// An identifier here that the Host does not carry switches nothing, and a
	// change that names some while leaving Enabled out switches nothing
	// either: a request that does not say which way is not read as one way.
	Switch []uint `json:"switch"`
}

// hostServicePortChanged is what the change did: how many assignments it wrote
// and how many it removed. The two are counted over the rows and not over the
// request, because a service port already assigned is asked for again without
// being written, and one that is not assigned is removed without a row going.
type hostServicePortChanged struct {
	Added   int `json:"added"`
	Removed int `json:"removed"`
	// Rescoped is how many assignments were moved to the scope the change
	// named, counted over the rows for the same reason: an identifier naming a
	// service port this Host does not carry moves nothing.
	Rescoped int `json:"rescoped"`
	// Switched is how many assignments were switched to the Enabled the
	// change carried, counted over the rows for the same reason.
	Switched int `json:"switched"`
}

// UpdateHostServicePorts adds and removes assignments of one Host, moves the
// ones it is told to move to the bind scope the change carries, and switches
// the ones it is told to switch on or off.
//
// The whole of the change lands or none of it does. The reconcile loop reads
// these rows to decide which tunnels to run, so a change that landed in part
// would leave the installation carrying traffic over a set of tunnels that no
// request asked for, and nothing later would put it right.
//
// @Summary      Add and remove assignments of this Host
// @Description  Takes a change and not the whole set: both lists are optional, and a request that changes nothing is answered rather than refused.
// @Description  added, removed, rescoped and switched count the rows written and not the ids sent.
// @Description  bind_scope is what the added assignments are opened to and what the ones named in rescope are moved to: loopback, wildcard, or left out for the wildcard. An assignment that is already there is left on the scope it holds unless rescope names it.
// @Description  enabled is whether the added assignments run and what the ones named in switch are switched to. Left out, the added ones run and nothing is switched. An assignment that is switched off stays assigned and runs no tunnel.
// @Tags         assignments
// @Accept   json
// @Produce  json
// @Security  CSRFToken
// @Param   id    path  int  true  "The id of the Host"
// @Param   body  body  api.hostServicePortChange  true  "The service port ids to add, to remove, to move to bind_scope and to switch to enabled"
// @Success  200  {object}  models.Response{data=api.hostServicePortChanged}  "The counts of what the change did. A token made without the read scope is answered with no data"
// @Failure  400  {object}  api.errorBody  "The same service port is in both lists, an id is not stored, or bind_scope is neither loopback nor wildcard"
// @Failure  404  {object}  api.errorBody  "No such Host"
// @Router       /host/{id}/service-port [put]
func (h *Handler) UpdateHostServicePorts(c *echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		return failure(c, http.StatusBadRequest, errHostIDInvalid, errorArgs{"reason": err.Error()})
	}

	// The body is read before the transaction is opened, for the reason
	// UpdateHost gives: reading it waits on the client, and the transaction
	// holds a lock until it is committed.
	var req hostServicePortChange
	err = c.Bind(&req)
	if err != nil {
		return unreadableBody(err).answer(c)
	}

	// The scope is held to the two words it may be. The column is under the
	// same rule in the database, which would refuse a third one with a failure
	// that says nothing to whoever sent it, and this refusal names the field.
	err = c.Validate(&req)
	if err != nil {
		return failure(c, http.StatusBadRequest, errRequestValidationFailed, errorArgs{"reason": err.Error()})
	}

	add := sortedIDs(req.Add)
	remove := sortedIDs(req.Remove)
	rescope := sortedIDs(req.Rescope)
	switched := sortedIDs(req.Switch)

	addEnabled := req.Enabled == nil || *req.Enabled

	// A service port named on both sides is refused rather than settled here.
	// Which of the two would win is a guess at what the request meant, and what
	// it decides is whether a tunnel to that service runs.
	both := idsIn(add, remove)
	if len(both) > 0 {
		return failure(c, http.StatusBadRequest, errAssignmentAddAndRemove, errorArgs{"ids": idList(both)})
	}

	tx := h.db.Begin()
	err = tx.Error
	if err != nil {
		h.logger.Error("failed to start the transaction", logid.DatabaseTransactionStartFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionBeginFailed)
	}
	defer rollbackUnlessDone(tx)

	// Read inside the transaction as in UpdateHost: the rows written below name
	// this Host, and a Host deleted between the read and them would be left
	// with assignments after it is gone.
	var host models.Host
	err = tx.First(&host, id).Error
	if err != nil {
		tx.Rollback()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return failure(c, http.StatusNotFound, errHostNotFound)
		}
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostFetchFailed)
	}

	// Every service port to be added is looked for before anything is written,
	// inside the same transaction, so that a request naming one that is not
	// stored changes nothing rather than landing the ones that were read first.
	// The refusal says which identifiers they are: the request is the thing
	// that is wrong and the client is the one that can put it right.
	if len(add) > 0 {
		var stored []uint
		err = tx.Model(&models.ServicePort{}).Where("id IN ?", add).Pluck("id", &stored).Error
		if err != nil {
			tx.Rollback()
			h.logger.Error("failed to fetch service ports", logid.ServicePortListFetchFailed.Field(), zap.Error(err))
			return failure(c, http.StatusInternalServerError, errServicePortListFailed)
		}

		missing := idsNotIn(add, stored)
		if len(missing) > 0 {
			tx.Rollback()
			return failure(c, http.StatusBadRequest, errAssignmentServicePortsMissing, errorArgs{"ids": idList(missing)})
		}
	}

	// An assignment that is already there is left where it is rather than
	// refused. The screen sends what it was told to change, and a box that was
	// ticked while the request was on its way is the state it asked for.
	added := 0
	if len(add) > 0 {
		var carried []uint
		err = tx.Model(&models.HostServicePort{}).
			Where("host_id = ? AND sp_id IN ?", host.ID, add).Pluck("sp_id", &carried).Error
		if err != nil {
			tx.Rollback()
			h.logger.Error("failed to fetch the service port assignments of a Host",
				logid.HostServicePortAssignmentsFetchFailed.Field(),
				zap.Error(err), zap.Uint64("host_id", id))
			return failure(c, http.StatusInternalServerError, errAssignmentUpdateFailed)
		}

		for _, spID := range idsNotIn(add, carried) {
			err = tx.Create(&models.HostServicePort{HostID: host.ID, SPID: spID, BindScope: req.BindScope,
				Enabled: addEnabled}).Error
			if err != nil {
				tx.Rollback()
				h.logger.Error("failed to assign a service port to a Host",
					logid.HostServicePortAssignFailed.Field(),
					zap.Error(err), zap.Uint64("host_id", id), zap.Uint("service_port_id", spID))
				return failure(c, http.StatusInternalServerError, errAssignmentUpdateFailed)
			}

			added++
		}
	}

	// The assignments named are moved to the scope the change carries. It runs
	// after the adds, so that a request adding an assignment and naming it here
	// as well leaves it on that scope either way, and before the removes, so
	// that an identifier on both sides ends up gone: taking an assignment away
	// is the larger of the two statements, and the row moved first is the row
	// removed second.
	//
	// The update is written straight to the column rather than read and saved
	// back. The rows are the ones the change named, the value is the one it
	// carries, and what is counted is how many rows the database wrote.
	rescoped := 0
	if len(rescope) > 0 {
		result := tx.Model(&models.HostServicePort{}).
			Where("host_id = ? AND sp_id IN ?", host.ID, rescope).
			Update("bind_scope", req.BindScope)
		if result.Error != nil {
			tx.Rollback()
			h.logger.Error("failed to move the service port assignments of a Host to a bind scope",
				logid.HostServicePortAssignFailed.Field(),
				zap.Error(result.Error), zap.Uint64("host_id", id))
			return failure(c, http.StatusInternalServerError, errAssignmentUpdateFailed)
		}

		rescoped = int(result.RowsAffected)
	}

	// The assignments named are switched to what the change carries, written
	// straight to the column for the reason the scope is. It sits beside the
	// rescope, after the adds and before the removes, for the same reasons.
	switchedRows := 0
	if len(switched) > 0 && req.Enabled != nil {
		result := tx.Model(&models.HostServicePort{}).
			Where("host_id = ? AND sp_id IN ?", host.ID, switched).
			Update("enabled", *req.Enabled)
		if result.Error != nil {
			tx.Rollback()
			h.logger.Error("failed to switch the service port assignments of a Host",
				logid.HostServicePortAssignFailed.Field(),
				zap.Error(result.Error), zap.Uint64("host_id", id))
			return failure(c, http.StatusInternalServerError, errAssignmentUpdateFailed)
		}

		switchedRows = int(result.RowsAffected)
	}

	// A service port that is not assigned is removed without a row going, and
	// that is not an error either: the state the request asked for is the state
	// it is left in.
	removed := 0
	if len(remove) > 0 {
		result := tx.Where("host_id = ? AND sp_id IN ?", host.ID, remove).Delete(&models.HostServicePort{})
		if result.Error != nil {
			tx.Rollback()
			h.logger.Error("failed to remove the service ports of a Host",
				logid.HostServicePortsRemoveFailed.Field(),
				zap.Error(result.Error), zap.Uint64("host_id", id))
			return failure(c, http.StatusInternalServerError, errAssignmentUpdateFailed)
		}

		removed = int(result.RowsAffected)
	}

	err = tx.Commit().Error
	if err != nil {
		h.logger.Error("failed to commit the transaction", logid.DatabaseTransactionCommitFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionCommitFailed)
	}

	// The loop is woken once the transaction is committed, as everywhere here,
	// and only when a row was written: a change that left the table as it was
	// leaves the tunnels the loop wants as they were, so there is nothing for a
	// pass to do about it.
	// A scope that was moved wakes it as well. How far a forwarded port reaches
	// is what the loop asks the far side for, so a row that changed scope is a
	// tunnel that has to be made again.
	// A row that was switched wakes it too: its tunnel is to be stopped or
	// started, which is the loop's to do.
	if added > 0 || removed > 0 || rescoped > 0 || switchedRows > 0 {
		h.manager.WakeReconcile()
	}

	// The counts are left out of the answer to a token that cannot read. They
	// are counted over the rows, so they say which of the service ports the
	// change named the Host carried before it, which is what the list under
	// read is for.
	return answerChange(c, http.StatusOK, hostServicePortChanged{Added: added, Removed: removed,
		Rescoped: rescoped, Switched: switchedRows}, nil)
}

// sortedIDs is the identifiers of a list, each of them once and in order, so
// that what is written and what a refusal names do not follow the order the
// request happened to be written in.
func sortedIDs(ids []uint) []uint {
	seen := make(map[uint]bool, len(ids))
	unique := make([]uint, 0, len(ids))

	for _, id := range ids {
		if seen[id] {
			continue
		}

		seen[id] = true
		unique = append(unique, id)
	}

	sort.Slice(unique, func(i, j int) bool { return unique[i] < unique[j] })

	return unique
}

// idsIn is the identifiers of ids that are in other, in the order of ids.
func idsIn(ids, other []uint) []uint {
	return idsOf(ids, other, true)
}

// idsNotIn is the identifiers of ids that are not in other, in the order of ids.
func idsNotIn(ids, other []uint) []uint {
	return idsOf(ids, other, false)
}

// idsOf is the identifiers of ids whose being in other is what is wanted.
func idsOf(ids, other []uint, wanted bool) []uint {
	in := make(map[uint]bool, len(other))
	for _, id := range other {
		in[id] = true
	}

	found := make([]uint, 0, len(ids))
	for _, id := range ids {
		if in[id] == wanted {
			found = append(found, id)
		}
	}

	return found
}

// idList is identifiers as a refusal names them.
func idList(ids []uint) string {
	text := make([]string, 0, len(ids))
	for _, id := range ids {
		text = append(text, strconv.FormatUint(uint64(id), 10))
	}

	return strings.Join(text, ", ")
}

// GetStatus answers the counts of the installation along with one page of the
// rows of the status table: the service port tunnels and the local forwards
// together, each row saying which of the two it is on kind.
//
// The counts are over every row and not over the page. They are what the
// status screen says the installation is doing, and counted over a page they
// would follow the page size around: total_rows would read as the size of the
// page, and a page without a connected tunnel on it would say that nothing is
// connected while the tunnels carry traffic.
//
// There are four of them and each counts both sorts of forward together, a
// local forward being a tunnel to whoever reads this answer. desired_tunnels
// is what should be running, as the last reconcile pass saw it: the manager
// keeps the number from the pass rather than reading the tables for it on
// every refresh of the screen, so a write shows in it once the pass it wakes
// has run. connected_tunnels, reconnecting_tunnels and error_tunnels are how
// many rows carry each of those statuses, a row whose route passes through a
// disabled Host counted in error_tunnels. The last two are apart because what
// they leave an operator to do differs: a row that is reconnecting is on its
// way back on its own, and one in error is waiting for somebody, and a single
// number over the two says nothing about which.
//
// The four do not add up to desired_tunnels, and are not meant to. A row that
// is still starting or that is held up at a host key is in none of the three,
// and a row that runs while nothing wants it is in one of them and not in
// desired_tunnels.
//
// What paging is done against is none of the four: it is total_rows, the rows
// of both tables, since the page is a cut through the two of them.
//
// q narrows the rows to the ones whose Host has it in its address or its
// description, or whose local or remote address has it. It narrows total_rows
// and the pages with them, and not the four counts: those say what the
// installation is doing, and a search on the screen does not change that.
//
// The page is ordered by Host, then by sort, then by the id the row carries
// within its sort. Host first is what keeps the rows of one Host together: an
// order that took the tunnels first and the forwards after would put the two
// halves of a Host pages apart. The order is stated rather than left to the
// database for the reason ListHosts states one; see there for what an order
// that is not stated does to LIMIT and OFFSET.
//
// @Summary      The counts of the Tunnel Manager server and one page of the status rows
// @Description  tunnels carries both sorts of forward: kind is service_port or local_forward, and sp_id is null on a local forward, which is carried by no service port. On a local forward row, local is the address opened on the Tunnel Manager server and remote the target reached from the Host, which is the mirror of what they hold on a service port row. Whether the target of a local forward answers is on the local forwards of its Host (forward_reach), not here.
// @Description  The counts are over every row and not over the page: they say what the Tunnel Manager server is doing, not what is on the page being looked at. There are four, and each counts the service port tunnels and the local forwards together: desired_tunnels is what should be running as of the last reconcile pass, which a change wakes, and connected_tunnels, reconnecting_tunnels and error_tunnels are how many rows are in each of those statuses. A row in jump_host_disabled, whose route has a disabled jump host, is counted in error_tunnels. A row that is starting or held up at a host key is in none of the three. total_rows is the rows of both sorts, which is what the pages are cut from.
// @Description  q narrows the rows and total_rows with them, and leaves the four counts over every row.
// @Tags         status
// @Produce  json
// @Param   page  query  int  false  "The page, counted from 1. Below 1 is read as 1, and a page past the last one is answered with the last page"
// @Param   size  query  int  false  "How many rows a page holds"  Enums(10, 20, 30, 50, 100)
// @Param   q     query  string  false  "Only the rows whose Host holds this text in its address or description, or whose local or remote address holds it, with ASCII letters matched in either case. % and _ are taken as written"
// @Success  200  {object}  models.Response{data=api.statusView}  "counts, and tunnels holding one page of the status rows"
// @Failure  400  {object}  api.errorBody  "page is not a number, or size is not one of the sizes taken"
// @Router       /status [get]
func (h *Handler) GetStatus(c *echo.Context) error {
	page, refused := readListPage(c)
	if refused != nil {
		return badListPage(c, refused)
	}

	// A count that is missing is an error rather than a field left out: the
	// answer without it reads as if every tunnel that should run does, which
	// is the very thing the field is there to show.
	desiredTunnels, err := h.manager.DesiredTunnelCount()
	if err != nil {
		h.logger.Error("failed to count the tunnels that should be running",
			logid.StatusTunnelsToRunCountFailed.Field(),
			zap.Error(err))
		return failure(c, http.StatusInternalServerError, errStatusDesiredCountFailed)
	}

	// The same count over the local forwards. It is asked of the manager for
	// the reason the tunnels are: what should be running is decided by the
	// pass, and a rule written out again here would be a second place keeping
	// it and would drift from the loop the moment either changed.
	//
	// A failed read is answered under the refusal of the tunnel count. The two
	// are one failure to the reader of this answer, and a code of its own
	// would be a message to write in every language the screen is served in.
	desiredLocalForwards, err := h.manager.DesiredLocalForwardCount()
	if err != nil {
		h.logger.Error("failed to count the local forwards that should be running",
			logid.LocalForwardCountFailed.Field(),
			zap.Error(err))
		return failure(c, http.StatusInternalServerError, errStatusDesiredCountFailed)
	}

	tunnelCounts, err := tunnelStatusCounts(h.db)
	if err != nil {
		h.logger.Error("failed to count the tunnels by status",
			logid.StatusConnectedTunnelsCountFailed.Field(),
			zap.Error(err))
		return failure(c, http.StatusInternalServerError, errStatusFetchFailed)
	}

	// The Hosts waiting for a host key approval are counted here and not listed
	// here, and the two counts are over every Host rather than over the page of
	// tunnels below.
	//
	// Over the page they would say nothing: a Host with four service ports has
	// four tunnels refused by the same key, so a page would carry the same
	// question four times and a Host whose tunnels are all on the next page
	// would not be asked about at all. What goes on the screen from these is
	// one line over the table, and the list behind it is read a page at a time
	// from ListHostKeysWaiting: an upgrade leaves every Host waiting at once,
	// and a list of two hundred of them in the answer this screen refreshes
	// itself from every few seconds is the load the paging is here to avoid.
	var hostKeysUnapproved int64

	err = hostKeysFirstApproval(h.db).Count(&hostKeysUnapproved).Error
	if err != nil {
		h.logger.Error("failed to count the Hosts", logid.HostCountFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errStatusFetchFailed)
	}

	var hostKeysMismatched int64

	err = hostKeysChanged(h.db).Count(&hostKeysMismatched).Error
	if err != nil {
		h.logger.Error("failed to count the Hosts", logid.HostCountFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errStatusFetchFailed)
	}

	// Where the page falls is worked out on the keys of both tables rather
	// than on the rows, because the page is a cut through the two of them at
	// once and neither table can say on its own where that cut is. The two
	// reads carry two columns each.
	//
	// The number of rows is counted off these lists rather than by a COUNT of
	// its own, so that what the answer says there and the page it hands over
	// are the one read. Two reads can straddle a row being written, and then
	// the screen is told a number of rows the page it was given does not fit.
	//
	// A search narrows both lists before the page is cut, so that the page and
	// total_rows are taken over the rows that match. The tunnels are narrowed
	// in SQL, the same way on this read and on the read of the page. The local
	// forwards that match are read whole, and the page is cut out of them
	// below; localForwardsMatching says why.
	q := readListSearch(c)

	tunnelRefs, err := statusTunnelRefs(h.db.Scopes(tunnelsMatching(q)))
	if err != nil {
		h.logger.Error("failed to count the tunnel rows", logid.StatusTunnelRowsCountFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errStatusFetchFailed)
	}

	// What the running forwards report is read once, before the search, so
	// that the rows a search finds by their listen address and the rows the
	// page then draws say the same thing about which half each one opened.
	states := h.manager.LocalForwardStatuses()

	var (
		forwardRefs     []statusRef
		matchedForwards []models.LocalForward
	)

	if q == "" {
		forwardRefs, err = statusLocalForwardRefs(h.db)
	} else {
		matchedForwards, err = localForwardsMatching(h.db, q, states)
		forwardRefs = localForwardRefsOf(matchedForwards)
	}

	if err != nil {
		h.logger.Error("failed to count the local forwards", logid.LocalForwardCountFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errStatusFetchFailed)
	}

	totalTunnels := int64(len(tunnelRefs))
	totalLocalForwards := int64(len(forwardRefs))

	refs := mergeStatusRefs(tunnelRefs, forwardRefs)

	page = page.fitTo(int64(len(refs)))
	split := splitStatusPage(refs, page.offset(), page.size)

	// Each table is then read with the LIMIT and OFFSET its own run on the
	// page comes to. A table with no row on this page is not read at all.
	var tunnels []models.Tunnel
	if split.tunnelCount > 0 {
		err = h.db.Scopes(tunnelsMatching(q)).Order("host_id, sp_id").
			Limit(split.tunnelCount).Offset(split.tunnelOffset).Find(&tunnels).Error
		if err != nil {
			h.logger.Error("failed to fetch the tunnel status", logid.StatusTunnelsFetchFailed.Field(), zap.Error(err))
			return failure(c, http.StatusInternalServerError, errStatusFetchFailed)
		}
	}

	var forwards []models.LocalForward
	if split.forwardCount > 0 && q != "" {
		forwards = matchedForwards[split.forwardOffset : split.forwardOffset+split.forwardCount]
	} else if split.forwardCount > 0 {
		err = h.db.Order("host_id, number").
			Limit(split.forwardCount).Offset(split.forwardOffset).Find(&forwards).Error
		if err != nil {
			h.logger.Error("failed to fetch local forwards", logid.LocalForwardListFetchFailed.Field(), zap.Error(err))
			return failure(c, http.StatusInternalServerError, errStatusFetchFailed)
		}
	}

	// The Hosts of the forwards on this page, which is what says whether a
	// forward reports at all and where its SSH connection goes. Only the Hosts
	// of the page are read: what is on the other pages is not being answered.
	hostByID, err := h.hostsOfLocalForwards(forwards)
	if err != nil {
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errStatusFetchFailed)
	}

	tunnelRows := make([]statusPageRow, 0, len(tunnels))
	for _, t := range tunnels {
		tunnelRows = append(tunnelRows, tunnelStatusRow(t))
	}

	forwardRows := make([]statusPageRow, 0, len(forwards))
	for _, lf := range forwards {
		forwardRows = append(forwardRows, localForwardStatusRow(lf, hostByID[lf.HostID], states))
	}

	rows := mergeStatusRows(tunnelRows, forwardRows)

	// The counts of the two sorts are added together here, at the one place
	// they leave for the screen. Each sort is counted where its status lives -
	// the tunnels in a column, the local forwards in what the manager holds -
	// and neither can be counted the way the other is.
	counts := tunnelCounts.plus(localForwardStatusCounts(states))

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data: statusView{
			ConnectedTunnels:    counts.connected,
			DesiredTunnels:      desiredTunnels + desiredLocalForwards,
			ErrorTunnels:        counts.errored,
			HostKeysMismatched:  hostKeysMismatched,
			HostKeysUnapproved:  hostKeysUnapproved,
			Page:                page.number,
			ReconnectingTunnels: counts.reconnecting,
			Size:                page.size,
			TotalRows:           totalTunnels + totalLocalForwards,
			Tunnels:             rows,
		},
	})
}

// hostsOfLocalForwards reads the Hosts the given forwards are carried by,
// keyed by id. A Host that is not there is simply not in the map, which is how
// a row left over from before a Host was deleted is answered.
func (h *Handler) hostsOfLocalForwards(forwards []models.LocalForward) (map[uint]*models.Host, error) {
	if len(forwards) == 0 {
		return nil, nil
	}

	ids := make([]uint, 0, len(forwards))
	seen := make(map[uint]bool, len(forwards))

	for _, lf := range forwards {
		if seen[lf.HostID] {
			continue
		}

		seen[lf.HostID] = true
		ids = append(ids, lf.HostID)
	}

	var hosts []models.Host
	err := h.db.Where("id IN ?", ids).Find(&hosts).Error
	if err != nil {
		return nil, err
	}

	hostByID := make(map[uint]*models.Host, len(hosts))
	for i := range hosts {
		hostByID[hosts[i].ID] = &hosts[i]
	}

	return hostByID, nil
}

// @Summary      The Host and the tunnels of that Host
// @Description  Not paged: a Host holds one tunnel per service port it carries.
// @Tags         status
// @Produce  json
// @Param   hostId  path  int  true  "The id of the Host"
// @Success  200  {object}  models.Response  "host, total_tunnels, connected_tunnels and tunnels"
// @Failure  404  {object}  api.errorBody  "No such Host"
// @Router       /status/{hostId} [get]
func (h *Handler) GetHostStatus(c *echo.Context) error {
	hostID, err := strconv.ParseUint(c.Param("hostId"), 10, 32)
	if err != nil {
		return failure(c, http.StatusBadRequest, errHostIDInvalid, errorArgs{"reason": err.Error()})
	}

	var host models.Host
	err = h.db.First(&host, hostID).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return failure(c, http.StatusNotFound, errHostNotFound)
		}
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostFetchFailed)
	}

	tunnels, err := h.manager.GetHostTunnels(uint(hostID))
	if err != nil {
		h.logger.Error("failed to fetch the tunnel status of the Host",
			logid.StatusHostTunnelsFetchFailed.Field(), zap.Error(err),
			zap.Uint64("host_id", hostID))
		return failure(c, http.StatusInternalServerError, errStatusFetchFailed)
	}

	route, err := jumpRouteOf(h.db, host.ID)
	if err != nil {
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostFetchFailed)
	}

	var connectedTunnels int
	for _, t := range *tunnels {
		if t.Status == "connected" {
			connectedTunnels++
		}
	}

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data: map[string]interface{}{
			"host":              hostViewOf(host, route, h.manager.SocksStatuses()),
			"total_tunnels":     len(*tunnels),
			"connected_tunnels": connectedTunnels,
			"tunnels":           tunnels,
		},
	})
}
