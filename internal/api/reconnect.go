package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// ReconnectHost drops every connection of one Host, and of every Host reached
// through it, and makes them again.
//
// It is what a change made on the Host itself needs, a change nothing here can
// see. An SSH server reads its configuration once for each connection, so a
// forward opened before GatewayPorts was changed stays on the addresses it was
// opened on, and asking for it again on the same connection is answered under
// the old setting. A new connection is served under the new one. A Host whose
// jump route passes through this one is reached over a connection to it, so
// its connections are made again as well, and one that kept failing there,
// AllowTcpForwarding off among the reasons, is tried again at once rather than
// at the end of its wait.
//
// Nothing about the Host is written. Its tunnels, local forwards and SOCKS5
// proxy, and those of the Hosts reached through it, are stopped by the next
// reconcile pass and started again by the same pass, so a Host that is
// disabled, or that nothing runs over, has nothing dropped and is answered
// with zero counts rather than refused.
//
// @Summary      Drop every connection of this Host and of the Hosts reached through it, and make them again
// @Description  Its service port tunnels, local forwards and SOCKS5 proxy, and those of every Host whose jump route passes through it, are stopped and started again on new SSH connections by the reconcile pass this request wakes. That is what a change to the SSH server of the Host, GatewayPorts and AllowTcpForwarding among them, needs: the server reads its configuration once for each connection, and a Host reached through it is reached over a connection to it. One of those that kept failing on the Host is tried again at once rather than at the end of its wait.
// @Description  The counts are what was running over the Host when the request came, its own and those of the Hosts reached through it, which is what is made again. A Host that is disabled or that nothing runs over is answered with zero counts.
// @Tags         hosts
// @Produce  json
// @Security  CSRFToken
// @Param   id  path  int  true  "The id of the Host"
// @Success  200  {object}  models.Response{data=tunnel.ReconnectCounts}  "What was running over the Host. A token made without the read scope is answered with no data"
// @Failure  400  {object}  api.errorBody  "The id is not a number"
// @Failure  404  {object}  api.errorBody  "No such Host"
// @Router       /host/{id}/reconnect [post]
func (h *Handler) ReconnectHost(c *echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		return failure(c, http.StatusBadRequest, errHostIDInvalid, errorArgs{"reason": err.Error()})
	}

	var host models.Host
	err = h.db.First(&host, id).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return failure(c, http.StatusNotFound, errHostNotFound)
		}
		h.logger.Error("failed to fetch Host", logid.HostFetchFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errHostFetchFailed)
	}

	// The counts are what was running over the Host, which is the status a
	// token that cannot read is refused, so it is answered without them.
	return answerChange(c, http.StatusOK, h.manager.RequestReconnect(host.ID), nil)
}
