package dns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/cloud/aws"
)

// route53 is the zones of one AWS profile, through the aws CLI.
type route53 struct {
	// run is aws.CLI.Route53.
	run     func(ctx context.Context, profile, op string, input any) ([]byte, error)
	profile string
}

func (r *route53) Provider() string { return KindRoute53 }

var (
	r53IDRE    = regexp.MustCompile(`^[A-Z0-9]{1,32}$`)
	errAWSRead = errors.New("aws's answer can't be read")
)

func (r *route53) call(ctx context.Context, op string, input, out any) error {
	b, err := r.run(ctx, r.profile, op, input)
	if err != nil {
		var e *aws.Route53Error
		if errors.As(err, &e) && e.Maybe && op == aws.ChangeResourceRecordSets {
			return errMaybe{err}
		}
		return err
	}
	if out == nil {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(out); err != nil {
		return errAWSRead
	}
	return nil
}

func (r *route53) Zones(ctx context.Context) ([]apps.Zone, error) {
	var out struct {
		HostedZones []struct {
			ID     string `json:"Id"`
			Name   string
			Config struct{ PrivateZone bool }
		}
		NextToken string
	}
	if err := r.call(ctx, aws.ListHostedZones, nil, &out); err != nil {
		return nil, err
	}
	if out.NextToken != "" {
		return nil, errors.New("aws gave only a part of the zones")
	}
	zones := []apps.Zone{}
	for _, z := range out.HostedZones {
		id := strings.TrimPrefix(z.ID, "/hostedzone/")
		if !r53IDRE.MatchString(id) {
			return nil, errAWSRead
		}
		zone := apps.Zone{ID: id, Name: strings.ToLower(strings.TrimSuffix(z.Name, ".")), Provider: KindRoute53}
		if z.Config.PrivateZone {
			zone.Note = "Private: only machines in its AWS network ask it."
		}
		zones = append(zones, zone)
	}
	return zones, nil
}

// r53Name writes a name as Route 53 does ("*" as \052, a dot at the end);
// r53Read reads one. Other escapes stay, and make the record read-only.
func r53Name(name string) string {
	return strings.Replace(name, "*", `\052`, 1) + "."
}

func r53Read(name string) string {
	return strings.ToLower(strings.Replace(strings.TrimSuffix(name, "."), `\052`, "*", 1))
}

func (r *route53) Records(ctx context.Context, zone apps.Zone) ([]apps.Record, error) {
	if !r53IDRE.MatchString(zone.ID) {
		return nil, fmt.Errorf("%w: zone id", ErrBad)
	}
	var out struct {
		ResourceRecordSets []map[string]any
		NextToken          string
		IsTruncated        bool
	}
	if err := r.call(ctx, aws.ListResourceRecordSets, map[string]string{"HostedZoneId": zone.ID}, &out); err != nil {
		return nil, err
	}
	// A zone always has its NS and SOA: a list without any is no list.
	if out.NextToken != "" || out.IsTruncated || len(out.ResourceRecordSets) == 0 {
		return nil, errors.New("aws gave only a part of the records")
	}
	records := make([]apps.Record, 0, len(out.ResourceRecordSets))
	for _, set := range out.ResourceRecordSets {
		records = append(records, r53Record(zone, set))
	}
	order(zone.Name, records)
	return records, nil
}

// str is a field as text ("" when it is not there).
func str(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	}
	return ""
}

func r53Record(zone apps.Zone, set map[string]any) apps.Record {
	r := apps.Record{Name: r53Read(str(set["Name"])), Type: str(set["Type"]), Values: []string{}}
	r.TTL, _ = strconv.Atoi(str(set["TTL"]))
	note := func(why string) {
		if r.ReadOnly == "" {
			r.ReadOnly = why
		}
	}
	r.Sum = sumOf(set)
	r.Raw, _ = json.Marshal(set)
	if r.Type == "SOA" || r.Type == "NS" && r.Name == zone.Name {
		note("The zone's own name servers: ferrybox never changes them.")
	}
	routed := ""
	if id := clip(str(set["SetIdentifier"]), 60); id != "" {
		routed = " (" + id + ")"
	}
	switch {
	case set["TrafficPolicyInstanceId"] != nil:
		note("A traffic policy of Route 53 made it.")
	case set["AliasTarget"] != nil:
		t, _ := set["AliasTarget"].(map[string]any)
		note("An alias to " + clip(strings.TrimSuffix(str(t["DNSName"]), "."), 120) + routed + ". Change it in Route 53.")
	case set["Weight"] != nil:
		note("Weighted " + str(set["Weight"]) + routed + ". Change it in Route 53.")
	case set["Region"] != nil:
		note("By latency, " + clip(str(set["Region"]), 40) + routed + ". Change it in Route 53.")
	case set["Failover"] != nil:
		note("Failover, " + strings.ToLower(clip(str(set["Failover"]), 40)) + routed + ". Change it in Route 53.")
	case set["GeoLocation"] != nil || set["GeoProximityLocation"] != nil:
		note("By the visitor's place" + routed + ". Change it in Route 53.")
	case set["CidrRoutingConfig"] != nil:
		note("By the visitor's address" + routed + ". Change it in Route 53.")
	case set["MultiValueAnswer"] != nil:
		note("One of several answers" + routed + ". Change it in Route 53.")
	case set["HealthCheckId"] != nil:
		note("It has a health check. Change it in Route 53.")
	}
	for _, k := range sortedKeys(set) {
		if !slices.Contains([]string{"Name", "Type", "TTL", "ResourceRecords"}, k) {
			note("It has a setting that ferrybox does not write: " + clip(k, 40) + ".")
		}
	}
	if n, err := cleanName(r.Name); err != nil || n != r.Name {
		note("Its name has characters ferrybox does not write.")
	}
	if !writable[r.Type] {
		note("ferrybox only shows " + clip(r.Type, 10) + " records.")
	}
	for _, raw := range r53Values(set) {
		v, ok := r53Value(r.Type, raw)
		if !ok {
			note("Its value is written in a way ferrybox does not read.")
		}
		if slices.Contains(r.Values, v) {
			note("It has the same value twice.")
		}
		r.Values = append(r.Values, v)
	}
	slices.Sort(r.Values)
	return r
}

func sortedKeys(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

// r53Values are a set's values as Route 53 has them.
func r53Values(set map[string]any) []string {
	var out []string
	list, _ := set["ResourceRecords"].([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		out = append(out, str(m["Value"]))
	}
	return out
}

func r53Value(typ, raw string) (string, bool) {
	v := raw
	if typ == "TXT" {
		t, ok := unquoteText(raw, true)
		if !ok {
			return raw, false
		}
		v = t
	}
	c, err := cleanValue(typ, v)
	if err != nil {
		return raw, false
	}
	return c, true
}

func (r *route53) fits(want, was *apps.Record) error {
	if want.Proxied {
		return fmt.Errorf("%w: only Cloudflare has a proxy", ErrBad)
	}
	if want.TTL == AutoTTL && (was == nil || was.TTL != AutoTTL) {
		return fmt.Errorf("%w: Route 53 has no automatic TTL; give %d to %d seconds", ErrBad, minTTL, maxTTL)
	}
	return checkTTL(want.TTL, was)
}

type r53Change struct {
	Action            string
	ResourceRecordSet any
}

func (r *route53) Set(ctx context.Context, zone apps.Zone, was *apps.Record, want apps.Record) error {
	return r.write(ctx, zone, was, &want)
}

func (r *route53) Delete(ctx context.Context, zone apps.Zone, rec apps.Record) error {
	return r.write(ctx, zone, &rec, nil)
}

// write sends one batch: DELETE of exactly what is there, CREATE of what is
// wanted, never UPSERT. Route 53 does both or neither, and refuses a DELETE
// that does not match and a CREATE of what is there, so a change by someone
// else after the read is never written over.
func (r *route53) write(ctx context.Context, zone apps.Zone, was, want *apps.Record) error {
	if err := guard(zone, was, want); err != nil {
		return err
	}
	if want != nil && want.Raw == nil {
		if err := r.fits(want, was); err != nil {
			return err
		}
	}
	records, err := r.Records(ctx, zone)
	if err != nil {
		return err
	}
	now, err := compare(records, was, want)
	if err != nil {
		return err
	}
	var changes []r53Change
	if now != nil {
		changes = append(changes, r53Change{"DELETE", now.Raw})
	}
	if want != nil {
		set := any(want.Raw)
		if want.Raw == nil {
			set = r53Set(now, want)
		}
		changes = append(changes, r53Change{"CREATE", set})
	}
	return r.call(ctx, aws.ChangeResourceRecordSets, map[string]any{"HostedZoneId": zone.ID, "ChangeBatch": map[string]any{"Changes": changes}}, nil)
}

// r53Set is want as Route 53 takes it. A value that stays is written just as
// it is there now.
func r53Set(now, want *apps.Record) map[string]any {
	as := map[string]string{}
	if now != nil && now.Type == want.Type {
		var set map[string]any
		if json.Unmarshal(now.Raw, &set) == nil {
			for _, raw := range r53Values(set) {
				if v, ok := r53Value(want.Type, raw); ok {
					as[v] = raw
				}
			}
		}
	}
	values := make([]map[string]string, 0, len(want.Values))
	for _, v := range want.Values {
		raw, ok := as[v]
		if !ok {
			if raw = v; want.Type == "TXT" {
				raw = quoteText(v)
			}
		}
		values = append(values, map[string]string{"Value": raw})
	}
	return map[string]any{"Name": r53Name(want.Name), "Type": want.Type, "TTL": want.TTL, "ResourceRecords": values}
}
