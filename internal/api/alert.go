package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/jollaman999/tunnel-manager/internal/alert"
	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/jollaman999/tunnel-manager/internal/settings"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
)

// alertTestSent is what a test that went through answers with.
type alertTestSent struct {
	// Channel is "webhook" or "smtp", whichever the test was sent through.
	Channel string `json:"channel"`
}

// alertTestSettings is the stored settings with what the body of a test names
// put over them, which is what a test is sent under. Nothing is stored: a test
// is how a screen finds out whether the boxes it holds would work before
// anybody saves them, and a test that saved them would be a save nobody
// pressed.
//
// mail is whether the test is the one that sends the mail password. That test
// is held to guardStoredPassword the way a save is, since a test that sent the
// stored password to a server named in the body would hand it to whoever named
// the server. The webhook test sends no password and is not held to it.
func (h *SettingsHandler) alertTestSettings(c *echo.Context, mail bool) (*settings.Settings, *refusal) {
	stored, err := settings.LoadOpened(h.db, h.cipher)
	if err != nil {
		h.logger.Error("failed to read the settings", logid.SettingsReadFailed.Field(), zap.Error(err))
		return nil, refuse(http.StatusInternalServerError, errSettingsReadFailed)
	}

	var req updateSettingsRequest

	err = c.Bind(&req)
	if err != nil {
		return nil, unreadableBody(err)
	}

	asked := *stored
	req.apply(&asked)

	err = asked.Validate()
	if err != nil {
		return nil, settingsRefusal(err, &asked)
	}

	if mail {
		refused := guardStoredPassword(&req, stored, &asked)
		if refused != nil {
			return nil, refused
		}
	}

	refused := alertTestTargetRefused(c, stored, &asked, mail)
	if refused != nil {
		return nil, refused
	}

	// The password is sealed for the test the way a save seals it, because
	// the sender opens it the way it opens a stored one. The sealed copy goes
	// nowhere but the message this test sends.
	err = req.applyPassword(&asked, h.cipher)
	if err != nil {
		h.logger.Error("failed to encrypt the mail password", logid.SettingsSmtpPasswordSealFailed.Field(), zap.Error(err))
		return nil, refuse(http.StatusInternalServerError, errSettingsSMTPPasswordSeal)
	}

	return &asked, nil
}

// alertTestTargetRefused refuses a test that goes somewhere the stored
// settings do not send the alerts, when the request came with a token that was
// not made with the read scope, and answers nil otherwise. Only the places of
// the channel tested count: the webhook address for the webhook test, and the
// mail server, its port, the recipients and the sender for the mail test.
//
// What a test sends names nothing of a Host, but what it answers names what
// went wrong on the way, and a test goes to any address this installation
// reaches: a refused connection, a certificate nobody signed and the status a
// server answered with each say what listens there. A token that picked the
// address would have the installation scan what it reaches for it, and even
// an answer cut to whether the test went through says which addresses take a
// post, while the post itself still goes out. alertTargetsRefused already
// keeps such a token from saving a place like that, so a test of one is a
// test of something it cannot keep, and is refused the way the save is. A
// test of the stored places goes where somebody who could read put them, and
// a session reads all of it anyway: both are answered as before.
func alertTestTargetRefused(c *echo.Context, stored *settings.Settings, asked *settings.Settings, mail bool) *refusal {
	if !tokenLacksScope(c, TokenScopeRead) {
		return nil
	}

	for _, added := range alertTargetsAdded(stored, asked) {
		if strings.HasPrefix(added, "alert.smtp.") == mail {
			return tokenScopeRefusal(c, TokenScopeRead)
		}
	}

	return nil
}

// The codes the reason of a failed test is named by to a token made without
// read, one for each alert.FailureKind, and their English.
const (
	textAlertTestReasonRefused         textCode = "settings.alert_test.reason.refused"
	textAlertTestReasonTimedOut        textCode = "settings.alert_test.reason.timed_out"
	textAlertTestReasonNoRoute         textCode = "settings.alert_test.reason.no_route"
	textAlertTestReasonNameNotResolved textCode = "settings.alert_test.reason.name_not_resolved"
	textAlertTestReasonTLS             textCode = "settings.alert_test.reason.tls"
	textAlertTestReasonStatus          textCode = "settings.alert_test.reason.status"
	textAlertTestReasonReply           textCode = "settings.alert_test.reason.reply"
	textAlertTestReasonWithheld        textCode = "settings.alert_test.reason.withheld"
)

// alertTestReasons is the code and the English of each kind of failure. The
// English of the two that carry a number is written with it as {status}.
var alertTestReasons = map[alert.FailureKind]struct {
	code    textCode
	english string
}{
	alert.FailureRefused:         {textAlertTestReasonRefused, "the connection was refused"},
	alert.FailureTimedOut:        {textAlertTestReasonTimedOut, "no answer came in time"},
	alert.FailureNoRoute:         {textAlertTestReasonNoRoute, "there is no route to the server"},
	alert.FailureNameNotResolved: {textAlertTestReasonNameNotResolved, "the name of the server did not resolve to an address"},
	alert.FailureTLS:             {textAlertTestReasonTLS, "TLS with the server failed or its certificate was not trusted"},
	alert.FailureStatus:          {textAlertTestReasonStatus, "the webhook answered with status {status}"},
	alert.FailureReply:           {textAlertTestReasonReply, "the mail server answered with code {status}"},
	alert.FailureOther:           {textAlertTestReasonWithheld, "a reason not shown to a token made without the read scope"},
}

// alertTestFailure is the answer to a test that did not go through: what went
// wrong as the sender wrote it, or, to a token made without read, only what
// sort of thing it was.
//
// A token without read is let test the stored places, and what went wrong on
// the way names them: the address and the port a dial failed on, the mail
// server's and the one a webhook redirected to among them, the name a
// certificate was not made for, and whatever words a server wrote after its
// status. GET /api/settings keeps those from that token, so the reason it is
// told is the kind of failure, with the status or the reply code for the two
// kinds that have one, since a number the protocol defines says nothing of
// where the server is. Whether the test went through, and why in that much,
// is still what a script holding the token needs to tell an operator.
func alertTestFailure(c *echo.Context, err error) *refusal {
	if !tokenLacksScope(c, TokenScopeRead) {
		return refuse(http.StatusBadGateway, errAlertTestFailed, errorArgs{"reason": err.Error()})
	}

	failed := alert.FailureOf(err)
	reason := alertTestReasons[failed.Kind]

	if reason.code == "" {
		reason = alertTestReasons[alert.FailureOther]
	}

	values := textArgs{}
	english := reason.english

	if failed.Kind == alert.FailureStatus || failed.Kind == alert.FailureReply {
		values["status"] = strconv.Itoa(failed.Status)
		english = strings.ReplaceAll(english, "{status}", values["status"])
	}

	return refuse(http.StatusBadGateway, errAlertTestFailed, errorArgs{"reason": english}).
		named(map[string]textCode{"reason": reason.code}, values)
}

// testEvent is the alert a test sends.
func testEvent() alert.Event {
	return alert.Event{
		Event:        alert.EventTest,
		Installation: alert.InstallationName(),
	}
}

// TestAlertWebhook posts a test alert to the webhook.
//
// @Summary      Post a test alert to the webhook
// @Description  The stored settings are used, with any alert setting the body names put over them; nothing is stored. The body is the one PUT /settings takes and may be left out. A body with no alert_webhook_url, or an empty one, posts to the stored address, which the answer does not name; one the body names is posted to instead. A webhook that is not reached, or answers outside 2xx, is answered with 502 and what went wrong in error_args.reason.
// @Description  A token that was not made with the read scope is refused with 403 under auth.token.scope_missing, scope read, when the body names an alert_webhook_url other than the stored one, since what went wrong says what listens at the address. The stored address is tested without read, and a session is not held to this. That token is told in error_args.reason only what sort of failure it was, named by error_args.reason_code (settings.alert_test.reason.refused, timed_out, no_route, name_not_resolved, tls, status or withheld), with the status the webhook answered in error_args.status, and not the address and the port a dial failed on, the one a redirect led to among them, nor what a certificate or the server said, since those name what GET /settings keeps from it. A session and a token with read are told the reason whole.
// @Tags         settings
// @Accept   json
// @Produce  json
// @Security  CSRFToken
// @Param   body  body  api.updateSettingsRequest  false  "Settings to test with instead of the stored ones"
// @Success  200  {object}  models.Response{data=api.alertTestSent}
// @Failure  400  {object}  api.errorBody  "A setting broke one of the rules, or no webhook address is set"
// @Failure  403  {object}  api.errorBody  "The body names another webhook address and the token does not carry the read scope"
// @Failure  502  {object}  api.errorBody  "The webhook was not reached or did not take the alert. A token made without the read scope is told only what sort of failure it was, in error_args.reason and error_args.reason_code"
// @Router       /settings/alert/test-webhook [post]
func (h *SettingsHandler) TestAlertWebhook(c *echo.Context) error {
	asked, refused := h.alertTestSettings(c, false)
	if refused != nil {
		return refused.answer(c)
	}

	if asked.AlertWebhookURL == "" {
		return failure(c, http.StatusBadRequest, errAlertTestWebhookOff)
	}

	err := h.alerts.Webhook(c.Request().Context(), asked.AlertWebhookURL, testEvent())
	if err != nil {
		h.logger.Warn("a test alert was not delivered",
			logid.AlertTestFailed.Field(),
			zap.String("channel", "webhook"),
			zap.Error(err))

		return alertTestFailure(c, err).answer(c)
	}

	h.logger.Info("sent a test alert", logid.AlertTestSent.Field(), zap.String("channel", "webhook"))

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data:    alertTestSent{Channel: "webhook"},
	})
}

// TestAlertSMTP sends a test alert by mail.
//
// @Summary      Send a test alert by mail
// @Description  The stored settings are used, with any alert setting the body names put over them, smtp_password among them; nothing is stored. The body is the one PUT /settings takes and may be left out. A body that changes smtp_host, smtp_port, smtp_username or smtp_security, or turns smtp_skip_verify on, has to carry smtp_password while a password is stored, or it is refused with 400 under settings.smtp_password.required. A message the mail server did not take is answered with 502 and what went wrong in error_args.reason.
// @Description  A token that was not made with the read scope is refused with 403 under auth.token.scope_missing, scope read, when the body names an smtp_host other than the stored one, changes smtp_port while smtp_host stays, adds an address to smtp_to, or names an smtp_from other than the stored one, since what went wrong says what listens at the address and which recipients the server knows, and what the server could not deliver goes back to the sender. The stored mail server is tested without read, and a session is not held to this. That token is told in error_args.reason only what sort of failure it was, named by error_args.reason_code (settings.alert_test.reason.refused, timed_out, no_route, name_not_resolved, tls, reply or withheld), with the code the mail server replied with in error_args.status, and not the address and the port a dial failed on, the recipients nor what a certificate or the server said, since those name what GET /settings keeps from it. A session and a token with read are told the reason whole.
// @Tags         settings
// @Accept   json
// @Produce  json
// @Security  CSRFToken
// @Param   body  body  api.updateSettingsRequest  false  "Settings to test with instead of the stored ones"
// @Success  200  {object}  models.Response{data=api.alertTestSent}
// @Failure  400  {object}  api.errorBody  "A setting broke one of the rules, no mail server is set, or the body moves the mail target without a new password"
// @Failure  403  {object}  api.errorBody  "The body sends the test somewhere the stored settings do not send the alerts, or from another sender, and the token does not carry the read scope"
// @Failure  502  {object}  api.errorBody  "The mail server was not reached or did not take the message. A token made without the read scope is told only what sort of failure it was, in error_args.reason and error_args.reason_code"
// @Router       /settings/alert/test-smtp [post]
func (h *SettingsHandler) TestAlertSMTP(c *echo.Context) error {
	asked, refused := h.alertTestSettings(c, true)
	if refused != nil {
		return refused.answer(c)
	}

	if asked.SMTPHost == "" {
		return failure(c, http.StatusBadRequest, errAlertTestSMTPOff)
	}

	err := h.alerts.Mail(c.Request().Context(), alert.ConfigOf(asked).SMTP, testEvent())
	if err != nil {
		h.logger.Warn("a test alert was not delivered",
			logid.AlertTestFailed.Field(),
			zap.String("channel", "smtp"),
			zap.Error(err))

		return alertTestFailure(c, err).answer(c)
	}

	h.logger.Info("sent a test alert", logid.AlertTestSent.Field(), zap.String("channel", "smtp"))

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data:    alertTestSent{Channel: "smtp"},
	})
}
