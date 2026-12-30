package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const temporaryPrefix = ".places-"

type point struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

type rate struct {
	EffectiveDate string `json:"effective_date"`
	Currency      string `json:"currency"`
	Scheme        string `json:"calculation_scheme"`
	PerKWh        string `json:"total_rate_kwh"`
	IdlePerMinute string `json:"total_rate_parking,omitempty"`
}

type place struct {
	SiteID               int32    `json:"site_id"`
	SiteType             string   `json:"site_type"`
	SiteCategory         string   `json:"site_category"`
	Name                 string   `json:"name"`
	NameEn               string   `json:"name_en"`
	Locale               string   `json:"locale"`
	Street               string   `json:"street"`
	City                 string   `json:"city"`
	State                string   `json:"state,omitempty"`
	Country              string   `json:"country"`
	AccessType           string   `json:"access_type"`
	OpenToPublic         bool     `json:"open_to_public"`
	MaxPower             float64  `json:"max_power"`
	PowerType            string   `json:"power_type"`
	Destination          point    `json:"destination"`
	Location             point    `json:"location"`
	Instructions         string   `json:"access_instructions"`
	Phone                string   `json:"phone_number"`
	Website              string   `json:"website"`
	Connectors           int      `json:"connectors"`
	Amenities            []string `json:"amenities"`
	ThirdParty           bool     `json:"third_party"`
	Preferred            bool     `json:"tesla_preferred_network"`
	Operator             string   `json:"operator"`
	LocationGUID         string   `json:"location_guid"`
	SupportsAvailability bool     `json:"supports_availability"`
	Rates                []rate   `json:"rates,omitempty"`
}

func toPlace(s Station, now time.Time) place {
	p := point{s.Lat, s.Lng}
	out := place{
		SiteID: s.SiteID(), SiteType: "DC", SiteCategory: "DestinationCharger", Name: s.Name, NameEn: s.Name, Locale: "en",
		Street: firstOf(s.Street, s.Name, fmt.Sprintf("%.5f, %.5f", s.Lat, s.Lng)), City: s.City, State: s.State, Country: s.Country,
		AccessType: "Public", OpenToPublic: s.Public,
		MaxPower: s.MaxPowerKW, PowerType: s.PowerType(), Destination: p, Location: p,
		Instructions: s.Instructions, Phone: s.Phone, Website: s.Website,
		Connectors: s.Stalls, Amenities: []string{},
		ThirdParty: false, Preferred: false, Operator: s.Operator,
		LocationGUID: s.GUID(), SupportsAvailability: s.Live || s.Tracked,
	}
	if !s.Public {
		out.AccessType = "Private"
	}
	if s.Price != nil {
		out.Rates = []rate{{
			EffectiveDate: now.AddDate(0, 0, -1).Format("2006-01-02"),
			Currency:      s.Price.Currency,
			Scheme:        "kwh",
			PerKWh:        strconv.FormatFloat(s.Price.PerKWh, 'f', -1, 64),
		}}
		if s.Price.IdlePerMinute > 0 {
			out.Rates[0].IdlePerMinute = strconv.FormatFloat(s.Price.IdlePerMinute, 'f', -1, 64)
		}
	}
	return out
}

func BuildPlaces(stations []Station, now time.Time) ([]byte, error) {
	out := bytes.NewBuffer(make([]byte, 0, len(stations)*800))
	out.WriteString(`{"destination_chargers":[`)
	for i, s := range stations {
		raw, err := json.Marshal(toPlace(s, now))
		if err != nil {
			return nil, err
		}
		if i > 0 {
			out.WriteByte(',')
		}
		out.Write(raw)
	}
	out.WriteString("]}")
	return out.Bytes(), nil
}

func same(path string, data []byte) bool {
	info, err := os.Stat(path)
	if err != nil || info.Size() != int64(len(data)) {
		return false
	}
	old, err := os.ReadFile(path)
	return err == nil && bytes.Equal(old, data)
}

func WriteIfChanged(path string, data []byte) (bool, error) {
	if same(path, data) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), temporaryPrefix+"*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Chmod(0o644)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return false, err
	}
	return true, os.Rename(tmp.Name(), path)
}
