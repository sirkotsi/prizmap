package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

var epdkSpacing = 500 * time.Millisecond

var turkeyTime = time.FixedZone("TRT", 3*60*60)

type EPDK struct {
	URL       string
	UserAgent string
	Details   int
	PerFetch  int
	Learn     int
	SeedFile  string
	ListFile  string
	FixedList bool
	Area      *BBox

	cacheDir     string
	list         []epdkStation
	listAt       time.Time
	listRetryAt  time.Time
	listFailures int
	smaller      int
	details      map[int64]epdkSnapshot
	warm         bool
	savedAt      time.Time
	failures     int
	answeredAt   time.Time
	blockedUntil time.Time
}

type epdkSnapshot struct {
	epdkDetail
	At       time.Time
	failedAt time.Time
	restored bool
	seeded   bool
	broken   bool
}

func (s epdkSnapshot) triedAt() time.Time {
	if s.failedAt.After(s.At) || s.restored {
		return s.failedAt
	}
	return s.At
}

func refused(err error) bool {
	var status StatusError
	return errors.As(err, &status) && slices.Contains([]int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests}, status.Code)
}

func (e *EPDK) pause(err error) {
	e.failures++
	wait := backoff(e.failures, 30*time.Minute)
	if refused(err) {
		wait = time.Hour
	}
	e.blockedUntil = time.Now().Add(wait)
}

func (e *EPDK) Restore(dir string) {
	e.cacheDir = dir
	var list []epdkStation
	if e.FixedList || !readCache(dir, cacheList, &list) || len(usable(list)) == 0 {
		list = nil
		readJSON(e.ListFile, &list)
	}
	e.list = usable(list)
	e.details = map[int64]epdkSnapshot{}
	for _, path := range []string{e.SeedFile, cachePath(dir, cacheDetails)} {
		var details map[int64]epdkSnapshot
		if !readJSON(path, &details) {
			continue
		}
		for id, d := range details {
			if d.At.Before(e.details[id].At) {
				continue
			}
			d.restored, d.seeded = true, path == e.SeedFile
			e.details[id] = d
		}
	}
}

func (e *EPDK) save() {
	if time.Since(e.savedAt) < 15*time.Minute {
		return
	}
	e.savedAt = time.Now()
	kept := map[int64]epdkSnapshot{}
	for id, d := range e.details {
		if d.seeded || d.At.IsZero() {
			continue
		}
		d.Sockets = slices.Clone(d.Sockets)
		for i := range d.Sockets {
			d.Sockets[i].Availability, d.Sockets[i].Prices = nil, nil
		}
		kept[id] = d
	}
	writeCache(e.cacheDir, cacheDetails, kept)
}

func (e *EPDK) prune() {
	if len(e.details) <= detailsMax {
		return
	}
	ids := slices.SortedFunc(maps.Keys(e.details), func(x, y int64) int { return e.details[x].At.Compare(e.details[y].At) })
	for _, id := range ids[:len(ids)-detailsMax] {
		delete(e.details, id)
	}
}

func usable(list []epdkStation) []epdkStation {
	seen := map[int64]bool{}
	return slices.DeleteFunc(list, func(s epdkStation) bool {
		bad := s.ID == 0 || seen[s.ID] || strings.EqualFold(strings.TrimSpace(s.Brand), "tesla") || !Station{Key: "epdk", Lat: s.Lat, Lng: s.Lng}.Valid()
		seen[s.ID] = true
		return bad
	})
}

type epdkStation struct {
	ID    int64
	Lat   float64
	Lng   float64
	Brand string
	Title string

	Current string  `json:",omitempty"`
	Address string  `json:",omitempty"`
	AC      uint32  `json:",omitempty"`
	DC      uint32  `json:",omitempty"`
	KW      float64 `json:",omitempty"`
	Price   float64 `json:",omitempty"`
	Also    []int64 `json:",omitempty"`
}

type epdkWindow struct {
	Status    string
	Price     float64
	StartTime string
	EndTime   string
}

type epdkDetail struct {
	Address       string
	Phone         string
	StationActive bool
	ServiceType   string
	Sockets       []struct {
		Type         string
		Power        float64
		Price        float64
		Prices       []epdkWindow
		Availability []epdkWindow
	}
}

func (e *EPDK) get(ctx context.Context, path string, timeout time.Duration, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(e.URL, "/")+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", e.UserAgent)
	return getJSON(req, out)
}

func (e *EPDK) refreshList(ctx context.Context) error {
	var list []epdkStation
	err := e.get(ctx, "/stations", time.Minute, &list)
	if err == nil {
		if list = usable(list); len(list) == 0 {
			err = errors.New("empty station list")
		} else if len(list) < len(e.list)/2 && e.smaller < 3 {
			e.smaller++
			err = fmt.Errorf("station list shrank from %d to %d", len(e.list), len(list))
		}
	}
	if err != nil {
		e.listFailures++
		e.listRetryAt = time.Now().Add(backoff(e.listFailures, 30*time.Minute))
		if refused(err) {
			e.pause(err)
		}
		return err
	}
	e.classify(ctx, list)
	e.list, e.listAt, e.listFailures, e.smaller = list, time.Now(), 0, 0
	writeCache(e.cacheDir, cacheList, list)
	return nil
}

func (e *EPDK) classify(ctx context.Context, list []epdkStation) {
	known := make(map[int64]epdkStation, len(e.list))
	for _, s := range e.list {
		known[s.ID] = s
	}
	for i := range list {
		old := known[list[i].ID]
		list[i].Current, list[i].Address = old.Current, old.Address
	}
	for _, kind := range []struct{ current, sockets string }{{"AC", `["AC_TYPE2"]`}, {"DC", `["DC_CCS","DC_CHADEMO"]`}} {
		var found []epdkStation
		err := e.get(ctx, "/stations/search/"+url.PathEscape(`{"text":"","socketTypes":`+kind.sockets+`}`), time.Minute, &found)
		if err != nil {
			log.Printf("epdk %s stations: %v", kind.current, err)
			if refused(err) {
				e.pause(err)
				return
			}
			continue
		}
		addresses := make(map[int64]string, len(found))
		for _, s := range found {
			addresses[s.ID] = s.Address
		}
		for i := range list {
			if address, ok := addresses[list[i].ID]; ok {
				list[i].Current, list[i].Address = kind.current, address
			}
		}
	}
}

func splitAddress(address string) (street, city string) {
	street = strings.Join(strings.Fields(address), " ")
	if i := strings.LastIndex(street, " "); i > 0 && strings.Contains(street[i:], "/") {
		return street[:i], street[i+1:]
	}
	return street, ""
}

func (e *EPDK) Fetch(ctx context.Context, b BBox) ([]Station, error) {
	if !b.Reaches(e.Area) {
		return nil, nil
	}
	now := time.Now()
	if (!e.FixedList || e.list == nil) && now.After(e.blockedUntil) && now.After(e.listRetryAt) && (e.listAt.IsZero() || now.Sub(e.listAt) > 6*time.Hour) {
		if err := e.refreshList(ctx); err != nil {
			if e.list == nil {
				return nil, err
			}
			log.Printf("epdk: %v", err)
		}
	}
	if e.list == nil {
		return nil, errors.New("epdk: no station list yet")
	}
	lat, lng := b.Center()
	center := Station{Lat: lat, Lng: lng}
	type ranked struct {
		epdkStation
		away float64
	}
	var near []ranked
	for _, s := range e.list {
		if s.Lat >= b.South && s.Lat <= b.North && s.Lng >= b.West && s.Lng <= b.East {
			near = append(near, ranked{s, distance(center, Station{Lat: s.Lat, Lng: s.Lng})})
		}
	}
	slices.SortFunc(near, func(x, y ranked) int { return cmp.Compare(x.away, y.away) })
	if time.Now().After(e.blockedUntil) {
		var ids []int64
		for _, s := range near[:min(len(near), cmp.Or(e.Details, 50))] {
			if s.ID > 0 {
				ids = append(append(ids, s.ID), s.Also...)
			}
		}
		e.refreshDetails(ctx, ids)
		var unknown []int64
		for _, s := range near[min(len(near), cmp.Or(e.Details, 50)):] {
			if len(unknown) == e.Learn {
				break
			}
			if d := e.details[s.ID]; s.ID > 0 && s.Current == "DC" && time.Since(d.At) > detailsAge && (d.failedAt.IsZero() || time.Since(d.failedAt) > 24*time.Hour) {
				unknown = append(unknown, s.ID)
			}
		}
		if now.After(e.blockedUntil) {
			e.refreshDetails(ctx, unknown)
		}
		e.prune()
		e.save()
	}
	out := make([]Station, 0, len(near))
	for _, s := range near {
		out = append(out, withListedPrice(s.station(e.joined(s.epdkStation), time.Now().In(turkeyTime))))
	}
	shareBrandPrices(out, func(i int) bool { return time.Since(e.details[near[i].ID].At) < pricesAge })
	for i, s := range near {
		if s.Price > 0 {
			out[i].Price = &Price{Currency: "TRY", PerKWh: s.Price}
		}
	}
	return out, nil
}

func (e *EPDK) joined(s epdkStation) epdkSnapshot {
	all := e.details[s.ID]
	all.Sockets = slices.Clone(all.Sockets)
	for _, id := range s.Also {
		part := e.details[id]
		stale := part.restored || time.Since(part.At) >= 10*time.Minute
		for _, socket := range part.Sockets {
			if stale || !part.StationActive {
				socket.Availability = nil
			}
			all.Sockets = append(all.Sockets, socket)
		}
	}
	return all
}

var listedACPrices = map[string]float64{"zes": 10.99, "trugo": 9.95, "eşarj": 9.90}

func withListedPrice(s Station) Station {
	if price, ok := listedACPrices[strings.ToLower(s.Operator)]; ok && s.Price == nil && s.PowerType() == "AC" && !inCyprus(s) {
		s.Price = &Price{Currency: "TRY", PerKWh: price}
	}
	return s
}

func inCyprus(s Station) bool {
	return s.Lat > 34 && s.Lat < 35.8 && s.Lng > 32 && s.Lng < 34.7
}

func pricedPerSite(s Station) bool {
	return slices.ContainsFunc([]string{"zes", "eşarj", "shell"}, func(name string) bool {
		return operatorID(name) == operatorID(s.Operator)
	})
}

func shareBrandPrices(stations []Station, recent func(int) bool) {
	type tier struct {
		brand string
		power float64
	}
	key := func(s Station) tier { return tier{operatorID(s.Operator), s.MaxPowerKW} }
	seen := map[tier]map[Price]int{}
	for i, s := range stations {
		if s.Price == nil || s.Operator == "" || pricedPerSite(s) || s.PowerType() != "DC" || !recent(i) {
			continue
		}
		if seen[key(s)] == nil {
			seen[key(s)] = map[Price]int{}
		}
		seen[key(s)][*s.Price]++
	}
	for i, s := range stations {
		if s.Price == nil || s.PowerType() != "DC" || recent(i) {
			continue
		}
		if prices := seen[key(s)]; len(prices) == 1 {
			for price, count := range prices {
				if count >= 3 {
					stations[i].Price = &price
				}
			}
		}
	}
}

func (e *EPDK) refreshDetails(ctx context.Context, near []int64) {
	limit := cmp.Or(e.PerFetch, 10)
	if e.details == nil {
		e.details = map[int64]epdkSnapshot{}
	}
	if !e.warm {
		e.warm, limit = true, len(near)
	}
	failures := 0
	due := slices.DeleteFunc(slices.Clone(near), func(id int64) bool {
		d := e.details[id]
		return d.broken && time.Since(d.failedAt) < 6*time.Hour
	})
	slices.SortStableFunc(due, func(x, y int64) int {
		return e.details[x].triedAt().Compare(e.details[y].triedAt())
	})
	for _, id := range due[:min(len(due), limit)] {
		if time.Since(e.details[id].triedAt()) < 5*time.Minute {
			continue
		}
		var d epdkDetail
		path := fmt.Sprintf("/stations/id/%d/%s", id, url.PathEscape(time.Now().In(turkeyTime).Format(time.DateTime)))
		err := e.get(ctx, path, 10*time.Second, &d)
		if err == nil && len(d.Sockets) == 0 {
			err = errors.New("no sockets")
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			old := e.details[id]
			var status StatusError
			old.broken = old.At.IsZero() && time.Since(e.answeredAt) < 10*time.Minute && errors.As(err, &status) && status.Code == http.StatusInternalServerError
			if !old.broken {
				failures++
			}
			if old.failedAt.IsZero() {
				log.Printf("epdk %d: %v", id, err)
			}
			old.failedAt = time.Now()
			e.details[id] = old
			if refused(err) || failures == 5 {
				log.Printf("epdk: pausing after %v", err)
				e.pause(err)
				return
			}
		} else {
			failures, e.failures, e.answeredAt = 0, 0, time.Now()
			e.details[id] = epdkSnapshot{epdkDetail: d, At: time.Now()}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(epdkSpacing):
		}
	}
}

func currentWindow(windows []epdkWindow, now time.Time) (epdkWindow, bool) {
	at := now.Format("2006-01-02T15:04:05")
	for _, w := range windows {
		if len(w.StartTime) >= len(at) && len(w.EndTime) >= len(at) && w.StartTime[:len(at)] <= at && at <= w.EndTime[:len(at)] {
			return w, true
		}
	}
	return epdkWindow{}, false
}

func (s epdkStation) station(d epdkSnapshot, now time.Time) Station {
	out := Station{
		Key: fmt.Sprintf("epdk/%d", s.ID), Name: strings.TrimSpace(s.Title), Operator: strings.TrimSpace(s.Brand),
		Lat: s.Lat, Lng: s.Lng, Country: "TR", Public: true, Tracked: true, Current: s.Current,
	}
	out.Street, out.City = splitAddress(s.Address)
	if d.At.IsZero() {
		return s.matchOperator(out)
	}
	out.Phone = d.Phone
	if d.Address != "" {
		out.Street, out.City = splitAddress(d.Address)
	}
	out.Public = d.ServiceType == "" || d.ServiceType == "HALKA_ACIK"
	out.Live = !d.restored && now.Sub(d.At) >= 0 && now.Sub(d.At) < 10*time.Minute
	for _, socket := range d.Sockets {
		counts := &out.AC
		if socket.Type == "DC" {
			counts = &out.DC
		}
		window, _ := currentWindow(socket.Availability, now)
		switch {
		case !d.StationActive || window.Status == "FAULT" || window.Status == "MAINTENANCE":
			counts.Down++
		case window.Status == "FREE":
			counts.Available++
		case window.Status == "IN_USE" || window.Status == "RESERVED":
			counts.Occupied++
		default:
			counts.Unknown++
		}
		price := socket.Price
		if tariff, ok := currentWindow(socket.Prices, now); ok {
			price = tariff.Price
		}
		if price > 0 && price < 1000 && (out.Price == nil || socket.Power > out.MaxPowerKW) {
			out.Price = &Price{Currency: "TRY", PerKWh: price}
		}
		out.MaxPowerKW = max(out.MaxPowerKW, socket.Power)
	}
	out.Stalls = len(d.Sockets)
	return s.matchOperator(out)
}

func (s epdkStation) matchOperator(out Station) Station {
	if s.AC+s.DC > 0 {
		out.AC, out.DC = resize(out.AC, s.AC), resize(out.DC, s.DC)
		out.Stalls = int(s.AC + s.DC)
	}
	if s.KW > 0 {
		out.MaxPowerKW = s.KW
	}
	if s.Price > 0 {
		out.Price = &Price{Currency: "TRY", PerKWh: s.Price}
	}
	return out
}

func resize(c Counts, target uint32) Counts {
	if total := c.Total(); total <= target {
		c.Unknown += target - total
		return c
	}
	if known := c.Available + c.Occupied; known >= target {
		if known == 0 {
			return Counts{}
		}
		available := c.Available * target / known
		return Counts{Available: available, Occupied: target - available}
	}
	c.Down = min(c.Down, target-c.Available-c.Occupied)
	c.Unknown = target - c.Available - c.Occupied - c.Down
	return c
}
