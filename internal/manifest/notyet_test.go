package manifest

import "testing"

func TestGroupsAndSeasonsAreRefusedUntilTheyCount(t *testing.T) {
	checkBoth(t, economyTool(`"per_day_calls":5`, `,"caps_by_group":{"vip":{"per_day_calls":9}}`), "do nothing yet")
	checkBoth(t, economyTool(`"per_day_calls":5`, `,"seasons":[{"name":"s","from":"2027-01-01T00:00:00Z","to":"2027-01-02T00:00:00Z"}]`), "do nothing yet")
}
