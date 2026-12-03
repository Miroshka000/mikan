package api

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/autotune"
	"mikan/internal/panel/devreport"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// What the mikan apps (MikanApp, Kabosu) reported of a node's inbounds (#304), by the
// network the devices were on: the operator and the place the app names, never an address
// (devreport). Beside them, the node's automatic changes and why the detector made each one
// (autotune.Why), so that a moved port or a replaced site can be traced to what was seen.

// ReportCounts are the reports of an inbound, or of one network of it, by outcome. A device
// counts once per devreport.Bucket, so the numbers are reports, not people.
type ReportCounts struct {
	OK      int64      `json:"ok" doc:"Отчёты, где подключение работало"`
	Failed  int64      `json:"failed" doc:"Отчёты, где подключение не работало: timeout, reset, refused, tls, dns и other вместе"`
	Blocked int64      `json:"blocked" doc:"Из failed: в том же отчёте работали два других подключения ноды, одно из них по тому же транспорту (TCP или UDP). Не работало только это. Одна подписка учитывается здесь не чаще раза в 10 минут, сколько бы у неё ни было устройств"`
	Timeout int64      `json:"timeout" doc:"Нет ответа вовремя"`
	Reset   int64      `json:"reset" doc:"Соединение оборвали"`
	Refused int64      `json:"refused" doc:"Порт отказал в соединении"`
	TLS     int64      `json:"tls" doc:"Не прошло рукопожатие TLS (REALITY)"`
	DNS     int64      `json:"dns" doc:"Имя сервера не разрешилось"`
	Other   int64      `json:"other" doc:"Другая ошибка"`
	AvgMs   int64      `json:"avg_ms,omitempty" doc:"Средняя задержка там, где подключение работало, мс. Нет, если приложения её не сообщили"`
	LastAt  *time.Time `json:"last_at,omitempty" doc:"Последний учтённый отчёт"`
}

// NetworkReports are an inbound's reports from one network.
type NetworkReports struct {
	Operator string       `json:"operator" doc:"Ключ оператора: MCC-MNC (250-01), номер AS (AS8359) или имя оператора строчными буквами. Пусто, если приложение не назвало оператора: тогда нет и страны с регионом"`
	Name     string       `json:"name,omitempty" doc:"Имя оператора, как его назвало приложение в последнем отчёте"`
	Country  string       `json:"country,omitempty" doc:"Страна, ISO 3166-1 alpha-2"`
	Region   string       `json:"region,omitempty" doc:"Регион, ISO 3166-2 (RU-MOW)"`
	Counts   ReportCounts `json:"counts"`
}

// InboundReports are the reports of one inbound of the node.
type InboundReports struct {
	ID       int64            `json:"id"`
	Name     string           `json:"name" doc:"Имя подключения в панели"`
	SubName  string           `json:"sub_name" doc:"Имя, которое видит клиент"`
	Counts   ReportCounts     `json:"counts" doc:"Все сети вместе"`
	Networks []NetworkReports `json:"networks" doc:"По сетям: больше всего blocked сверху, затем failed, затем ok. Не больше 50"`
	More     int              `json:"more,omitempty" doc:"Сколько сетей не вошло в networks: у них меньше всего отчётов. Их отчёты учтены в counts"`
}

// nodeReportsNetworks is the most networks the node's view lists of an inbound, the first in
// its order: an app names its network itself, and one that names a new one each time must
// not make the view of a week grow without end. The rest are in the inbound's sums and More.
const nodeReportsNetworks = 50

// NodeDeviceReports is what the apps reported of a node's inbounds in a range.
type NodeDeviceReports struct {
	On       bool             `json:"on" doc:"Отчёты приложений принимаются (настройка device_reports). Выключено: новых нет, пришедшие раньше хранятся 7 дней"`
	Since    time.Time        `json:"since" doc:"Начало периода: учтены десятиминутки, начавшиеся не раньше него"`
	Inbounds []InboundReports `json:"inbounds" doc:"Подключения ноды, о которых есть отчёты, в порядке подключений ноды"`
}

type nodeDeviceReportsInput struct {
	ID    int64  `path:"id" minimum:"1"`
	Range string `query:"range" enum:"1h,24h,7d" default:"24h" doc:"За какой период"`
}

type nodeDeviceReportsOutput struct{ Body NodeDeviceReports }

// reportRanges are the periods of node-device-reports.
var reportRanges = map[string]time.Duration{"1h": time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour}

// AutoWhy is why the detector made an automatic change (autotune.Why): what the devices'
// activity showed, what the apps reported, or both.
type AutoWhy struct {
	Activity *AutoWhyActivity `json:"activity,omitempty" doc:"По активности устройств: до каких подключений ноды они доходят"`
	Reports  *AutoWhyReports  `json:"reports,omitempty" doc:"По отчётам приложений mikan"`
}

// AutoWhyActivity is autotune.WhyActivity.
type AutoWhyActivity struct {
	Blocked  int `json:"blocked" doc:"Устройства, которые доходили до других подключений ноды и не доходили до этого"`
	Reached  int `json:"reached" doc:"Устройства, которые до него доходили"`
	Networks int `json:"networks" doc:"В скольких сетях (/24 или /64) были отрезанные устройства"`
}

// AutoWhyReports is autotune.WhyReports.
type AutoWhyReports struct {
	OK        int              `json:"ok" doc:"Отчёты, где подключение работало"`
	Blocked   int              `json:"blocked" doc:"Отчёты, где не работало только оно"`
	Networks  int              `json:"networks" doc:"В скольких сетях (оператор и регион) были такие отчёты"`
	Handshake int              `json:"handshake" doc:"Из blocked: рукопожатие TLS не прошло или его оборвали (так блокируют по имени сайта)"`
	Top       []AutoWhyNetwork `json:"top" doc:"Сети с больше всего blocked, до 5"`
}

// AutoWhyNetwork is autotune.WhyNetwork.
type AutoWhyNetwork struct {
	Operator string `json:"operator" doc:"Ключ оператора, как в отчётах устройств"`
	Name     string `json:"name,omitempty" doc:"Имя оператора от приложения"`
	Country  string `json:"country,omitempty"`
	Region   string `json:"region,omitempty"`
	Blocked  int    `json:"blocked"`
}

// NodeAutoEvent is one automatic change of a node's inbound.
type NodeAutoEvent struct {
	ID        int64     `json:"id"`
	InboundID int64     `json:"inbound_id"`
	Inbound   string    `json:"inbound" doc:"Имя подключения, которое видит клиент"`
	Kind      string    `json:"kind" enum:"port,sni"`
	Network   string    `json:"network,omitempty" doc:"У смены порта: tcp или udp"`
	Old       string    `json:"old"`
	New       string    `json:"new"`
	Reason    string    `json:"reason" enum:"blocked,target_down,still_blocked,busy,default_site"`
	At        time.Time `json:"at"`
	Why       *AutoWhy  `json:"why,omitempty" doc:"Что увидел детектор блокировок. Нет у смен не из-за блокировки и у сделанных до версии, где это появилось"`
}

type nodeAutoEventsOutput struct {
	Body struct {
		Items []NodeAutoEvent `json:"items" doc:"Последние 100, новые сверху"`
	}
}

// nodeAutoEventsLimit is how many of a node's latest automatic changes the admin sees.
const nodeAutoEventsLimit = 100

func (h *handlers) registerDeviceReports() {
	huma.Register(h.api, huma.Operation{OperationID: "node-device-reports", Method: http.MethodGet, Path: "/api/v1/nodes/{id}/device-reports", Summary: "Отчёты устройств о подключениях ноды",
		Description: "Что сообщают приложения mikan (Mikan, Kabosu) о подключениях ноды: по операторам и регионам, работает ли подключение и как не работает. " +
			"Одно устройство учитывается не чаще раза в 10 минут. Панель хранит только оператора и регион из отчёта, без адресов и устройств.", Tags: []string{"node"}}, h.nodeDeviceReports)
	huma.Register(h.api, huma.Operation{OperationID: "node-auto-events", Method: http.MethodGet, Path: "/api/v1/nodes/{id}/auto-events", Summary: "Автоматические смены на ноде",
		Description: "Последние автоматические смены порта и сайта маскировки у подключений ноды и почему они сделаны.", Tags: []string{"node"}}, h.nodeAutoEvents)
}

func (h *handlers) nodeDeviceReports(ctx context.Context, in *nodeDeviceReportsInput) (*nodeDeviceReportsOutput, error) {
	if _, err := h.getNode(ctx, in.ID); err != nil {
		return nil, err
	}
	on, err := h.d.Settings.On(ctx, settings.DeviceReports)
	if err != nil {
		return nil, err
	}
	span, ok := reportRanges[in.Range]
	if !ok {
		span = reportRanges["24h"]
	}
	since := h.d.Now().Add(-span).UTC().Truncate(time.Second)
	rows, err := h.d.Store.Q.ListNodeDeviceReports(ctx, db.ListNodeDeviceReportsParams{NodeID: in.ID, Bucket: since.Unix()})
	if err != nil {
		return nil, err
	}
	out := &nodeDeviceReportsOutput{Body: NodeDeviceReports{On: on, Since: since, Inbounds: []InboundReports{}}}
	if len(rows) == 0 {
		return out, nil
	}
	byInbound := map[int64][]db.ListNodeDeviceReportsRow{}
	for _, r := range rows {
		byInbound[r.InboundID] = append(byInbound[r.InboundID], r)
	}
	inbounds, err := h.d.Store.Q.ListNodeInbounds(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	for _, x := range inbounds {
		if rs := byInbound[x.ID]; len(rs) > 0 {
			out.Body.Inbounds = append(out.Body.Inbounds, inboundReports(x, rs))
		}
	}
	return out, nil
}

// reportSum adds rows up; the average and the last report are worked out once, at the end.
type reportSum struct {
	c              ReportCounts
	msSum, msCount int64
	last           int64
}

func (s *reportSum) add(r db.ListNodeDeviceReportsRow) {
	o := devreport.Outcome(r.Outcome)
	switch o {
	case devreport.OK:
		s.c.OK += r.Devices
	case devreport.Timeout:
		s.c.Timeout += r.Devices
	case devreport.Reset:
		s.c.Reset += r.Devices
	case devreport.Refused:
		s.c.Refused += r.Devices
	case devreport.TLS:
		s.c.TLS += r.Devices
	case devreport.DNS:
		s.c.DNS += r.Devices
	default:
		s.c.Other += r.Devices
	}
	if o.Failed() {
		s.c.Failed += r.Devices
	}
	s.c.Blocked += r.Blocked
	s.msSum += r.MsSum
	s.msCount += r.MsCount
	s.last = max(s.last, r.LastAt)
}

func (s reportSum) counts() ReportCounts {
	c := s.c
	if s.msCount > 0 {
		c.AvgMs = s.msSum / s.msCount
	}
	if s.last > 0 {
		at := store.Time(s.last)
		c.LastAt = &at
	}
	return c
}

// networkKey is a network of the node's view: an operator in its place.
type networkKey struct{ operator, country, region string }

// inboundReports sums an inbound's rows by network and in all; a network's name is the one
// its apps gave last. Past nodeReportsNetworks, the networks last in the order are counted,
// not listed.
func inboundReports(x db.Inbound, rows []db.ListNodeDeviceReportsRow) InboundReports {
	var all reportSum
	type network struct {
		sum    reportSum
		name   string
		nameAt int64
	}
	nets := map[networkKey]*network{}
	var order []networkKey
	for _, r := range rows {
		all.add(r)
		k := networkKey{r.Operator, r.Country, r.Region}
		n := nets[k]
		if n == nil {
			n = &network{}
			nets[k] = n
			order = append(order, k)
		}
		n.sum.add(r)
		if r.OperatorName != "" && (n.name == "" || r.LastAt > n.nameAt) {
			n.name, n.nameAt = r.OperatorName, r.LastAt
		}
	}
	v := InboundReports{ID: x.ID, Name: x.Name, SubName: domain.ProxyName(x), Counts: all.counts(), Networks: make([]NetworkReports, 0, len(order))}
	for _, k := range order {
		n := nets[k]
		v.Networks = append(v.Networks, NetworkReports{Operator: k.operator, Name: n.name, Country: k.country, Region: k.region, Counts: n.sum.counts()})
	}
	slices.SortFunc(v.Networks, func(a, b NetworkReports) int {
		return cmp.Or(cmp.Compare(b.Counts.Blocked, a.Counts.Blocked), cmp.Compare(b.Counts.Failed, a.Counts.Failed), cmp.Compare(b.Counts.OK, a.Counts.OK),
			cmp.Compare(a.Operator, b.Operator), cmp.Compare(a.Country, b.Country), cmp.Compare(a.Region, b.Region))
	})
	if len(v.Networks) > nodeReportsNetworks {
		v.More = len(v.Networks) - nodeReportsNetworks
		v.Networks = v.Networks[:nodeReportsNetworks]
	}
	return v
}

func (h *handlers) nodeAutoEvents(ctx context.Context, in *nodeIDInput) (*nodeAutoEventsOutput, error) {
	if _, err := h.getNode(ctx, in.ID); err != nil {
		return nil, err
	}
	events, err := h.d.Store.Q.ListNodeInboundEvents(ctx, db.ListNodeInboundEventsParams{NodeID: in.ID, Limit: nodeAutoEventsLimit})
	if err != nil {
		return nil, err
	}
	out := &nodeAutoEventsOutput{}
	out.Body.Items = make([]NodeAutoEvent, 0, len(events))
	if len(events) == 0 {
		return out, nil
	}
	inbounds, err := h.d.Store.Q.ListNodeInbounds(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(inbounds))
	for _, x := range inbounds {
		names[x.ID] = domain.ProxyName(x)
	}
	for _, e := range events {
		out.Body.Items = append(out.Body.Items, NodeAutoEvent{ID: e.ID, InboundID: e.InboundID, Inbound: names[e.InboundID], Kind: e.Kind, Network: e.Network,
			Old: e.OldValue, New: e.NewValue, Reason: e.Reason, At: store.Time(e.CreatedAt), Why: autoWhy(autotune.ParseWhy(e.Evidence))})
	}
	return out, nil
}

// autoWhy is w as the API shows it; nil for the zero Why, an event the detector did not make.
func autoWhy(w autotune.Why) *AutoWhy {
	if w.Activity == nil && w.Reports == nil {
		return nil
	}
	v := &AutoWhy{}
	if a := w.Activity; a != nil {
		v.Activity = &AutoWhyActivity{Blocked: a.Blocked, Reached: a.Reached, Networks: a.Networks}
	}
	if r := w.Reports; r != nil {
		v.Reports = &AutoWhyReports{OK: r.OK, Blocked: r.Blocked, Networks: r.Networks, Handshake: r.Handshake, Top: make([]AutoWhyNetwork, 0, len(r.Top))}
		for _, n := range r.Top {
			v.Reports.Top = append(v.Reports.Top, AutoWhyNetwork{Operator: n.Operator, Name: n.Name, Country: n.Country, Region: n.Region, Blocked: n.Blocked})
		}
	}
	return v
}
