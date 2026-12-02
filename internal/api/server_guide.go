package api

import (
	"bytes"
	_ "embed"
	"html/template"
	"net/http"
	"sort"

	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
)

//go:embed guide.html
var guideHTML string

var guideTemplate = template.Must(template.New("guide").Parse(guideHTML))

type guideCombo struct {
	ID, Name string
	Members  int
}

// serveGuide renders the Vietnamese install and usage guide for the launcher and proxy, with
// commands pointing at the host the browser used. It needs no auth: it lists only combo ids,
// names and alias pins, which every key holder already sees in /v1/models.
func (s *Server) serveGuide(c *gin.Context) {
	data := struct {
		Base    string
		Aliases []launcherAlias
		Combos  []guideCombo
	}{Base: requestBaseURL(c)}
	data.Aliases = s.launcherAliasPins(c.Request.Context())
	if svc := combo.Current(); svc != nil {
		if list, err := svc.ListEnabled(c.Request.Context()); err == nil {
			for _, item := range list {
				data.Combos = append(data.Combos, guideCombo{ID: item.ID, Name: item.Name, Members: len(item.Members)})
			}
			sort.Slice(data.Combos, func(i, j int) bool { return data.Combos[i].ID < data.Combos[j].ID })
		}
	}
	var buf bytes.Buffer
	if err := guideTemplate.Execute(&buf, data); err != nil {
		log.WithError(err).Error("guide: render")
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", buf.Bytes())
}
