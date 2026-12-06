package tests

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/elastic/go-elasticsearch/v8"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"treehole_next/config"
	. "treehole_next/models"
)

func productionRequest(t *testing.T, method, path string, userID int, admin bool, body Map) (int, []byte) {
	t.Helper()
	var requestBody []byte
	var err error
	if body != nil {
		requestBody, err = json.Marshal(body)
		require.NoError(t, err)
	}
	payload, err := json.Marshal(Map{
		"id":                     userID,
		"is_admin":               admin,
		"has_answered_questions": true,
	})
	require.NoError(t, err)
	token := "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".signature"
	req, err := http.NewRequest(strings.ToUpper(method), path, bytes.NewReader(requestBody))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Consumer-Username", fmt.Sprint(userID))
	res, err := App.Test(req, -1)
	require.NoError(t, err)
	responseBody, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	return res.StatusCode, responseBody
}

func requireProductionStatus(t *testing.T, expected int, method, path string, userID int, admin bool, body Map) []byte {
	t.Helper()
	status, responseBody := productionRequest(t, method, path, userID, admin, body)
	require.Equalf(t, expected, status, "response: %s", responseBody)
	return responseBody
}

func responseItems(t *testing.T, body []byte) []Map {
	t.Helper()
	var items []Map
	require.NoError(t, json.Unmarshal(body, &items))
	return items
}

func itemIDs(items []Map, key string) map[int]bool {
	ids := make(map[int]bool, len(items))
	for _, item := range items {
		if value, ok := item[key].(float64); ok {
			ids[int(value)] = true
		}
	}
	return ids
}

func responseDataIDs(t *testing.T, body []byte) map[int]bool {
	t.Helper()
	var response Map
	require.NoError(t, json.Unmarshal(body, &response))
	ids := make(map[int]bool)
	for _, value := range response["data"].([]any) {
		ids[int(value.(float64))] = true
	}
	return ids
}

func TestHiddenAndDeletedHoleAccessInProduction(t *testing.T) {
	originalDB := DB
	testDB := originalDB.Begin()
	require.NoError(t, testDB.Error)
	originalMode := config.Config.Mode
	originalES := ES
	DB = testDB
	config.Config.Mode = "production"
	ES = nil
	t.Cleanup(func() {
		testDB.Rollback()
		DB = originalDB
		config.Config.Mode = originalMode
		ES = originalES
	})

	const regularUserID = 910001
	const adminUserID = 910002
	for _, userID := range []int{regularUserID, adminUserID} {
		require.NoError(t, DB.Create(&User{ID: userID}).Error)
		require.NoError(t, DB.Create(&FavoriteGroup{
			FavoriteGroupID: 0,
			UserID:          userID,
			Name:            "默认收藏夹",
		}).Error)
	}
	require.NoError(t, DB.Create(&FavoriteGroup{
		FavoriteGroupID: 1,
		UserID:          regularUserID,
		Name:            "另一个收藏夹",
	}).Error)

	division := Division{Name: "sec-pr2", Description: "security regression"}
	require.NoError(t, DB.Create(&division).Error)
	visibleHole := Hole{DivisionID: division.ID, UserID: regularUserID, Reply: 1, FavoriteCount: 1, SubscriptionCount: 1}
	hiddenHole := Hole{DivisionID: division.ID, UserID: regularUserID, Reply: 1, FavoriteCount: 1, SubscriptionCount: 1, Hidden: true}
	deletedHole := Hole{DivisionID: division.ID, UserID: regularUserID, Reply: 1, FavoriteCount: 1, SubscriptionCount: 1}
	for _, hole := range []*Hole{&visibleHole, &hiddenHole, &deletedHole} {
		require.NoError(t, DB.Create(hole).Error)
	}

	uniqueSearchText := "securitypr2searchtoken"
	type floorPair struct{ first, reply Floor }
	pairs := make(map[int]*floorPair)
	for _, hole := range []*Hole{&visibleHole, &hiddenHole, &deletedHole} {
		pair := &floorPair{
			first: Floor{HoleID: hole.ID, Ranking: 0, UserID: regularUserID, Content: "first floor"},
			reply: Floor{HoleID: hole.ID, Ranking: 1, UserID: regularUserID, Content: uniqueSearchText},
		}
		require.NoError(t, DB.Create(&pair.first).Error)
		require.NoError(t, DB.Create(&pair.reply).Error)
		pairs[hole.ID] = pair
	}
	require.NoError(t, DB.Create(&FloorMention{
		FloorID:   pairs[visibleHole.ID].first.ID,
		MentionID: pairs[visibleHole.ID].reply.ID,
	}).Error)
	for _, inaccessible := range []*Hole{&hiddenHole, &deletedHole} {
		require.NoError(t, DB.Create(&FloorMention{
			FloorID:   pairs[visibleHole.ID].first.ID,
			MentionID: pairs[inaccessible.ID].reply.ID,
		}).Error)
	}

	division.Pinned = []int{visibleHole.ID, hiddenHole.ID, deletedHole.ID}
	require.NoError(t, DB.Model(&division).Select("Pinned").Updates(&division).Error)

	oldSubscriptionTime := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, hole := range []*Hole{&visibleHole, &hiddenHole, &deletedHole} {
		require.NoError(t, DB.Create(&UserFavorite{
			UserID: regularUserID, FavoriteGroupID: 0, HoleID: hole.ID,
		}).Error)
		require.NoError(t, DB.Create(&UserSubscription{
			UserID: regularUserID, HoleID: hole.ID, CreatedAt: oldSubscriptionTime,
		}).Error)
	}
	require.NoError(t, DB.Model(&FavoriteGroup{}).
		Where("user_id = ? AND favorite_group_id = ?", regularUserID, 0).
		UpdateColumn("count", 3).Error)

	hiddenReport := Report{FloorID: pairs[hiddenHole.ID].reply.ID, UserID: regularUserID, Reason: "hidden"}
	deletedReport := Report{FloorID: pairs[deletedHole.ID].reply.ID, UserID: regularUserID, Reason: "deleted"}
	visibleReport := Report{FloorID: pairs[visibleHole.ID].reply.ID, UserID: regularUserID, Reason: "visible"}
	for _, report := range []*Report{&hiddenReport, &deletedReport, &visibleReport} {
		require.NoError(t, DB.Create(report).Error)
	}
	require.NoError(t, DB.Delete(&deletedHole).Error)

	// Collection-like lists stay successful and omit inaccessible records.
	for _, hole := range []*Hole{&hiddenHole, &deletedHole} {
		body := requireProductionStatus(t, 200, "get", fmt.Sprintf("/api/holes/%d/floors", hole.ID), regularUserID, false, nil)
		require.Empty(t, responseItems(t, body))
		body = requireProductionStatus(t, 200, "get", fmt.Sprintf("/api/floors?hole_id=%d", hole.ID), regularUserID, false, nil)
		require.Empty(t, responseItems(t, body))
		requireProductionStatus(t, 404, "get", fmt.Sprintf("/api/floors/%d", pairs[hole.ID].reply.ID), regularUserID, false, nil)
	}
	replies := itemIDs(responseItems(t, requireProductionStatus(t, 200, "get", "/api/users/me/floors", regularUserID, false, nil)), "id")
	require.True(t, replies[pairs[visibleHole.ID].reply.ID])
	require.False(t, replies[pairs[hiddenHole.ID].reply.ID])
	require.False(t, replies[pairs[deletedHole.ID].reply.ID])

	var visibleFloorResponse Map
	require.NoError(t, json.Unmarshal(requireProductionStatus(t, 200, "get", fmt.Sprintf("/api/floors/%d", pairs[visibleHole.ID].first.ID), regularUserID, false, nil), &visibleFloorResponse))
	mentions := visibleFloorResponse["mention"].([]any)
	require.Len(t, mentions, 1)
	require.EqualValues(t, pairs[visibleHole.ID].reply.ID, mentions[0].(map[string]any)["id"])

	// Both like APIs reject inaccessible targets before touching either table.
	for _, hole := range []*Hole{&hiddenHole, &deletedHole} {
		floorID := pairs[hole.ID].reply.ID
		var before Floor
		require.NoError(t, DB.First(&before, floorID).Error)
		requireProductionStatus(t, 404, "post", fmt.Sprintf("/api/floors/%d/like/1", floorID), regularUserID, false, nil)
		requireProductionStatus(t, 404, "put", fmt.Sprintf("/api/floors/%d", floorID), regularUserID, false, Map{"like": "add"})
		var after Floor
		require.NoError(t, DB.First(&after, floorID).Error)
		require.Equal(t, before.Like, after.Like)
		var likeCount int64
		require.NoError(t, DB.Model(&FloorLike{}).Where("floor_id = ? AND user_id = ?", floorID, regularUserID).Count(&likeCount).Error)
		require.Zero(t, likeCount)
	}

	// Favorites and subscriptions filter both representations and edit responses.
	for _, path := range []string{"/api/user/favorites", "/api/users/subscriptions"} {
		ids := itemIDs(responseItems(t, requireProductionStatus(t, 200, "get", path, regularUserID, false, nil)), "id")
		require.True(t, ids[visibleHole.ID])
		require.False(t, ids[hiddenHole.ID])
		require.False(t, ids[deletedHole.ID])
		plain := responseDataIDs(t, requireProductionStatus(t, 200, "get", path+"?plain=true", regularUserID, false, nil))
		require.True(t, plain[visibleHole.ID])
		require.False(t, plain[hiddenHole.ID])
		require.False(t, plain[deletedHole.ID])
		requireProductionStatus(t, 404, "post", path, regularUserID, false, Map{"hole_id": hiddenHole.ID})
	}
	requireProductionStatus(t, 404, "put", "/api/user/favorites", regularUserID, false, Map{
		"hole_ids": []int{hiddenHole.ID}, "favorite_group_id": 0,
	})
	requireProductionStatus(t, 404, "put", "/api/user/favorites/move", regularUserID, false, Map{
		"hole_ids": []int{hiddenHole.ID}, "from_favorite_group_id": 0, "to_favorite_group_id": 1,
	})
	var favoriteCount int64
	require.NoError(t, DB.Model(&UserFavorite{}).Where("user_id = ? AND favorite_group_id = 0", regularUserID).Count(&favoriteCount).Error)
	require.EqualValues(t, 3, favoriteCount)
	var hiddenSubscription UserSubscription
	require.NoError(t, DB.First(&hiddenSubscription, "user_id = ? AND hole_id = ?", regularUserID, hiddenHole.ID).Error)
	require.WithinDuration(t, oldSubscriptionTime, hiddenSubscription.CreatedAt, time.Second)

	// Explicit deletes remain cleanup operations even after the target is hidden/deleted.
	for _, hole := range []*Hole{&hiddenHole, &deletedHole} {
		favoriteResponse := requireProductionStatus(t, 200, "delete", "/api/user/favorites", regularUserID, false, Map{"hole_id": hole.ID})
		require.False(t, responseDataIDs(t, favoriteResponse)[hole.ID])
		subscriptionResponse := requireProductionStatus(t, 200, "delete", "/api/users/subscriptions", regularUserID, false, Map{"hole_id": hole.ID})
		require.False(t, responseDataIDs(t, subscriptionResponse)[hole.ID])
		var cleaned Hole
		require.NoError(t, DB.Unscoped().First(&cleaned, hole.ID).Error)
		require.Zero(t, cleaned.FavoriteCount)
		require.Zero(t, cleaned.SubscriptionCount)
	}
	requireProductionStatus(t, 404, "delete", "/api/user/favorites", regularUserID, false, Map{"hole_id": 987654321})

	regularPinned := itemIDs(responseItems(t, mustPinned(t, requireProductionStatus(t, 200, "get", fmt.Sprintf("/api/divisions/%d", division.ID), regularUserID, false, nil))), "id")
	require.True(t, regularPinned[visibleHole.ID])
	require.False(t, regularPinned[hiddenHole.ID])
	require.False(t, regularPinned[deletedHole.ID])

	// Database search uses the same parent-hole scope.
	regularSearch := itemIDs(responseItems(t, requireProductionStatus(t, 200, "get", "/api/floors/search?search="+uniqueSearchText, regularUserID, false, nil)), "hole_id")
	require.True(t, regularSearch[visibleHole.ID])
	require.False(t, regularSearch[hiddenHole.ID])
	require.False(t, regularSearch[deletedHole.ID])

	// Stale Elasticsearch hits are hydrated through the same database scope.
	indexed := make(chan struct{}, 1)
	searchServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Elastic-Product", "Elasticsearch")
		if !strings.Contains(r.URL.Path, "_search") {
			select {
			case indexed <- struct{}{}:
			default:
			}
			_ = json.NewEncoder(w).Encode(Map{"result": "created"})
			return
		}
		hits := make([]Map, 0, 3)
		for _, hole := range []*Hole{&hiddenHole, &deletedHole, &visibleHole} {
			hits = append(hits, Map{
				"_index": "floors",
				"_id":    fmt.Sprint(pairs[hole.ID].reply.ID),
			})
		}
		_ = json.NewEncoder(w).Encode(Map{"hits": Map{"hits": hits}})
	}))
	defer searchServer.Close()
	var err error
	ES, err = elasticsearch.NewTypedClient(elasticsearch.Config{Addresses: []string{searchServer.URL}})
	require.NoError(t, err)

	// Mention resolution on writes uses the same scope. Wait for the async index
	// request so the test can restore the global ES client without racing it.
	mentionContent := fmt.Sprintf("##%d ##%d ##%d", pairs[visibleHole.ID].reply.ID, pairs[hiddenHole.ID].reply.ID, pairs[deletedHole.ID].reply.ID)
	var createdFloor Map
	require.NoError(t, json.Unmarshal(requireProductionStatus(t, 201, "post", fmt.Sprintf("/api/holes/%d/floors", visibleHole.ID), regularUserID, false, Map{"content": mentionContent}), &createdFloor))
	createdMentions := createdFloor["mention"].([]any)
	require.Len(t, createdMentions, 1)
	require.EqualValues(t, pairs[visibleHole.ID].reply.ID, createdMentions[0].(map[string]any)["id"])
	select {
	case <-indexed:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for asynchronous floor indexing")
	}

	regularSearch = itemIDs(responseItems(t, requireProductionStatus(t, 200, "get", "/api/floors/search?search="+uniqueSearchText, regularUserID, false, nil)), "hole_id")
	require.True(t, regularSearch[visibleHole.ID])
	require.False(t, regularSearch[hiddenHole.ID])
	require.False(t, regularSearch[deletedHole.ID])

	// A report remains visible to its owner, but its inaccessible association is null.
	requireProductionStatus(t, 404, "post", "/api/reports", regularUserID, false, Map{
		"floor_id": pairs[hiddenHole.ID].reply.ID,
		"reason":   "must not be appended",
	})
	var unchangedHiddenReport Report
	require.NoError(t, DB.First(&unchangedHiddenReport, hiddenReport.ID).Error)
	require.Equal(t, hiddenReport.Reason, unchangedHiddenReport.Reason)
	for _, report := range []*Report{&hiddenReport, &deletedReport} {
		var response Map
		require.NoError(t, json.Unmarshal(requireProductionStatus(t, 200, "get", fmt.Sprintf("/api/reports/%d", report.ID), regularUserID, false, nil), &response))
		require.Nil(t, response["floor"])
	}
	var visibleReportResponse Map
	require.NoError(t, json.Unmarshal(requireProductionStatus(t, 200, "get", fmt.Sprintf("/api/reports/%d", visibleReport.ID), regularUserID, false, nil), &visibleReportResponse))
	require.NotNil(t, visibleReportResponse["floor"])

	// Administrators retain review access to hidden and soft-deleted parents.
	for _, hole := range []*Hole{&hiddenHole, &deletedHole} {
		requireProductionStatus(t, 200, "get", fmt.Sprintf("/api/floors/%d", pairs[hole.ID].reply.ID), adminUserID, true, nil)
	}
	adminSearch := itemIDs(responseItems(t, requireProductionStatus(t, 200, "get", "/api/floors/search?search="+uniqueSearchText, adminUserID, true, nil)), "hole_id")
	require.True(t, adminSearch[visibleHole.ID])
	require.True(t, adminSearch[hiddenHole.ID])
	require.True(t, adminSearch[deletedHole.ID])
	adminPinned := itemIDs(responseItems(t, mustPinned(t, requireProductionStatus(t, 200, "get", fmt.Sprintf("/api/divisions/%d", division.ID), adminUserID, true, nil))), "id")
	require.True(t, adminPinned[hiddenHole.ID])
	require.False(t, adminPinned[deletedHole.ID])
}

func mustPinned(t *testing.T, body []byte) []byte {
	t.Helper()
	var response Map
	require.NoError(t, json.Unmarshal(body, &response))
	pinned, err := json.Marshal(response["pinned"])
	require.NoError(t, err)
	return pinned
}
