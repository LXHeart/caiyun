package api

import (
	"encoding/json"
	"fmt"
	"time"
)

// VerifyNineGridResult reads existing artwork without creating files or sending telemetry.
func (api *CaiyunAPI) VerifyNineGridResult(result *NineGridResult) error {
	if result == nil || len(result.FileIDs) != 11 || result.DynamicID == "" {
		return fmt.Errorf("缺少本次九宫格真实作品回执")
	}
	result.FilesVerified, result.AuditVerified, result.DynamicVerified = false, false, false
	if err := api.verifyNineGridFiles(result.FileIDs); err != nil {
		return err
	}
	result.FilesVerified = true
	data, err := api.nineGridRequest("/file/getAuditResult", map[string]string{"fileId": result.FileIDs[0]})
	if err != nil {
		return err
	}
	var audit struct {
		Result *struct {
			Status *int `json:"status"`
		} `json:"contentAuditResult"`
	}
	if json.Unmarshal(data, &audit) != nil || audit.Result == nil || audit.Result.Status == nil || *audit.Result.Status != 2 {
		return fmt.Errorf("九宫格封面复查未确认审核通过")
	}
	result.AuditVerified = true
	if err := api.waitNineGridRecord(result.DynamicID, time.Sleep); err != nil {
		return err
	}
	result.DynamicVerified = true
	return nil
}
