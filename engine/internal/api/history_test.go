package api

import (
	"testing"

	"bindhole/engine/internal/bind"
)

const historyPath = "/api/zones/example.test/history"

func versions(c *client) []bind.Version {
	c.t.Helper()
	return get[struct{ Versions []bind.Version }](c, historyPath).Versions
}

func restorePath(id string) string { return historyPath + "/" + id + "/restore" }

func TestHistory(t *testing.T) {
	c, _ := zoneClient(t)
	res := c.expect(200, "", "GET", historyPath, "")
	if res.body != `{"deleted":false,"versions":[],"more":false}`+"\n" {
		t.Errorf("a zone without history: %s", res.body)
	}
	c.expect(201, "", "POST", "/api/zones/example.test/records",
		`{"name": "mail", "type": "A", "data": ["192.0.2.5"]}`)
	got := versions(c)
	if len(got) != 1 || got[0].Serial != 7 || len(got[0].Added) != 1 || len(got[0].Removed) != 0 {
		t.Fatalf("got %+v", got)
	}

	c.expect(200, "", "POST", restorePath(got[0].ID), "")
	c.expectRecords("?name=mail")
	after := versions(c)
	if len(after) != 2 || len(after[0].Removed) != 1 {
		t.Fatalf("after the restore: %+v", after)
	}
	older := get[struct{ Versions []bind.Version }](c, historyPath+"?before="+after[0].ID)
	if len(older.Versions) != 1 || older.Versions[0].ID != after[1].ID {
		t.Errorf("older than the newest: %+v", older.Versions)
	}

	c.expect(404, "version_not_found", "POST", restorePath("20200101T000000.000000Z"), "")
	c.expect(404, "version_not_found", "POST", restorePath("latest"), "")
	c.expect(404, "zone_not_found", "GET", "/api/zones/other.test/history", "")
}

func TestDeletedZones(t *testing.T) {
	c, _ := zoneClient(t)
	deleted := func(want string) {
		t.Helper()
		res := c.expect(200, "", "GET", "/api/deleted-zones", "")
		if res.body != `{"zones":[`+want+"]}\n" {
			t.Errorf("the deleted zones are %s", res.body)
		}
	}
	deleted("")
	c.expect(204, "", "DELETE", "/api/zones/example.test", "")
	deleted(`"example.test"`)
	if !get[struct{ Deleted bool }](c, historyPath).Deleted {
		t.Error("the history does not say that the zone is deleted")
	}

	c.expect(200, "", "POST", restorePath(versions(c)[0].ID), "")
	deleted("")
	c.expect(200, "", "GET", "/api/zones/example.test", "")
}
