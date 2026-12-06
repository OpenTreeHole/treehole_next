package tests

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"treehole_next/config"
	. "treehole_next/models"
)

func reportStatusAs(t *testing.T, method, path string, userID int, isAdmin bool, body Map) int {
	t.Helper()

	var requestBody []byte
	var err error
	if body != nil {
		requestBody, err = json.Marshal(body)
		require.NoError(t, err)
	}
	payload, err := json.Marshal(Map{
		"id":                     userID,
		"is_admin":               isAdmin,
		"has_answered_questions": true,
	})
	require.NoError(t, err)
	token := "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".signature"

	req, err := http.NewRequest(method, path, bytes.NewReader(requestBody))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Consumer-Username", strconv.Itoa(userID))

	oldMode := config.Config.Mode
	config.Config.Mode = "production"
	defer func() { config.Config.Mode = oldMode }()

	res, err := App.Test(req, -1)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	return res.StatusCode
}

func TestReportAuthorization(t *testing.T) {
	ownerID := 101
	otherUserID := 102
	adminID := 103
	userIDs := []int{ownerID, otherUserID, adminID}
	for _, userID := range userIDs {
		require.NoError(t, DB.Create(&User{ID: userID}).Error)
	}

	var seed Report
	require.NoError(t, DB.First(&seed, REPORT_BASE_ID).Error)
	report := Report{FloorID: seed.FloorID, UserID: ownerID, Reason: "authorization regression"}
	require.NoError(t, DB.Create(&report).Error)
	t.Cleanup(func() {
		require.NoError(t, DB.Delete(&report).Error)
		require.NoError(t, DB.Where("user_id IN ?", userIDs).Delete(&FavoriteGroup{}).Error)
		require.NoError(t, DB.Delete(&User{}, userIDs).Error)
	})

	path := fmt.Sprintf("/api/reports/%d", report.ID)
	require.Equal(t, http.StatusOK, reportStatusAs(t, http.MethodGet, path, ownerID, false, nil))
	require.Equal(t, http.StatusNotFound, reportStatusAs(t, http.MethodGet, path, otherUserID, false, nil))
	require.Equal(t, http.StatusOK, reportStatusAs(t, http.MethodGet, path, adminID, true, nil))
	require.Equal(t, http.StatusForbidden, reportStatusAs(t, http.MethodGet, "/api/reports", ownerID, false, nil))
	require.Equal(t, http.StatusOK, reportStatusAs(t, http.MethodGet, "/api/reports", adminID, true, nil))
}

func TestNonAdminCannotDealReport(t *testing.T) {
	ordinaryUserID := 104
	adminID := 105
	userIDs := []int{ordinaryUserID, adminID}
	for _, userID := range userIDs {
		require.NoError(t, DB.Create(&User{ID: userID}).Error)
	}
	report := Report{
		FloorID: REPORT_FLOOR_BASE_ID + 18,
		UserID:  ordinaryUserID,
		Reason:  "authorization regression",
	}
	require.NoError(t, DB.Create(&report).Error)
	t.Cleanup(func() {
		require.NoError(t, DB.Where("url = ?", fmt.Sprintf("/api/reports/%d", report.ID)).Delete(&Message{}).Error)
		require.NoError(t, DB.Where("type = ? AND user_id = ?", AdminLogTypeDeleteReport, adminID).Delete(&AdminLog{}).Error)
		require.NoError(t, DB.Delete(&report).Error)
		require.NoError(t, DB.Where("user_id IN ?", userIDs).Delete(&FavoriteGroup{}).Error)
		require.NoError(t, DB.Delete(&User{}, userIDs).Error)
	})

	var logsBefore, messagesBefore int64
	require.NoError(t, DB.Model(&AdminLog{}).Count(&logsBefore).Error)
	require.NoError(t, DB.Model(&Message{}).Count(&messagesBefore).Error)

	path := fmt.Sprintf("/api/reports/%d", report.ID)
	result := Map{"result": "forged result"}
	require.Equal(t, http.StatusForbidden, reportStatusAs(t, http.MethodDelete, path, ordinaryUserID, false, result))

	var unchanged Report
	require.NoError(t, DB.First(&unchanged, report.ID).Error)
	require.False(t, unchanged.Dealt)
	require.Zero(t, unchanged.DealtBy)
	require.Empty(t, unchanged.Result)

	var logsAfter, messagesAfter int64
	require.NoError(t, DB.Model(&AdminLog{}).Count(&logsAfter).Error)
	require.NoError(t, DB.Model(&Message{}).Count(&messagesAfter).Error)
	require.Equal(t, logsBefore, logsAfter)
	require.Equal(t, messagesBefore, messagesAfter)

	require.Equal(t, http.StatusOK, reportStatusAs(t, http.MethodDelete, path, adminID, true, Map{"result": "handled"}))
	require.NoError(t, DB.First(&unchanged, report.ID).Error)
	require.True(t, unchanged.Dealt)
	require.Equal(t, adminID, unchanged.DealtBy)
	require.Equal(t, "handled", unchanged.Result)
}

func TestOrdinaryUserCanStillCreateReport(t *testing.T) {
	userID := 106
	floorID := REPORT_FLOOR_BASE_ID + 19
	t.Cleanup(func() {
		require.NoError(t, DB.Where("user_id = ? AND floor_id = ?", userID, floorID).Delete(&Report{}).Error)
		require.NoError(t, DB.Where("user_id = ?", userID).Delete(&FavoriteGroup{}).Error)
		require.NoError(t, DB.Delete(&User{}, userID).Error)
	})

	require.Equal(t, http.StatusNoContent, reportStatusAs(t, http.MethodPost, "/api/reports", userID, false, Map{
		"floor_id": floorID,
		"reason":   "ordinary report",
	}))

	var count int64
	require.NoError(t, DB.Model(&Report{}).Where("user_id = ? AND floor_id = ?", userID, floorID).Count(&count).Error)
	require.EqualValues(t, 1, count)
}
