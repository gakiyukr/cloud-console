package store

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/gakiyukr/cloud-console/internal/db"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestAWSAccountAndMachineCRUD(t *testing.T) {
	conn := openTestDB(t)
	id, err := CreateAWSAccount(conn, NewAWSAccount{
		Name: "aws-main", CredentialCiphertext: "cipher", CredentialIV: "iv", AccessKeyHint: "TEST",
		EncryptionKeyVersion: 1, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	account, err := GetAWSAccount(conn, id)
	if err != nil || account == nil {
		t.Fatalf("GetAWSAccount: %v %v", account, err)
	}
	if !account.IsDefault {
		t.Fatal("第一個帳號應自動設為預設")
	}
	if _, err := CreateAWSAccount(conn, NewAWSAccount{
		Name: "aws-main", CredentialCiphertext: "cipher", CredentialIV: "iv", AccessKeyHint: "TEST",
		EncryptionKeyVersion: 1, Enabled: true,
	}); err == nil {
		t.Fatal("重複名稱應失敗")
	}

	machineID, err := CreateMachine(conn, Machine{
		AWSAccountID: &id, Region: "us-east-1", InstanceID: "i-123", Name: "web", Platform: "ec2",
	})
	if err != nil {
		t.Fatal(err)
	}
	machines, err := ListMachines(conn, "ec2")
	if err != nil || len(machines) != 1 {
		t.Fatalf("ListMachines: %v %v", machines, err)
	}
	if _, err := CreateMachine(conn, Machine{
		AWSAccountID: &id, Region: "us-east-1", InstanceID: "i-123", Name: "dup", Platform: "ec2",
	}); err == nil {
		t.Fatal("重複機器應失敗")
	}
	if err := DeleteMachine(conn, machineID); err != nil {
		t.Fatal(err)
	}
}

func TestOperationLogsAndRegions(t *testing.T) {
	conn := openTestDB(t)
	awsID, err := CreateAWSAccount(conn, NewAWSAccount{
		Name: "aws", CredentialCiphertext: "c", CredentialIV: "i", AccessKeyHint: "X",
		EncryptionKeyVersion: 1, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ReplaceAccountRegions(conn, awsID, "ec2", []string{"us-east-1", "eu-west-1"}); err != nil {
		t.Fatal(err)
	}
	regions, err := ListAccountRegions(conn, awsID, "ec2")
	if err != nil || len(regions) != 2 {
		t.Fatalf("ListAccountRegions: %v %v", regions, err)
	}
	action := "start"
	instance := "i-1"
	if err := InsertOperationLog(conn, OperationLog{
		Action: action, InstanceID: &instance, Status: "success", AWSAccountID: &awsID,
	}); err != nil {
		t.Fatal(err)
	}
	logs, err := ListOperationLogs(conn, LogFilter{AccountID: "1", Limit: 10})
	if err != nil || len(logs) != 1 {
		t.Fatalf("ListOperationLogs: %v %v", logs, err)
	}

	aliyunAccount, err := CreateAliyunAccount(conn, "aliyun", "AK", "c", "i", "hint", "cn-hongkong", "international", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := InsertOperationLog(conn, OperationLog{
		Action: "stop", InstanceID: &instance, Status: "success", AliyunAccountID: &aliyunAccount.ID,
	}); err != nil {
		t.Fatal(err)
	}
	accountID := strconv.FormatInt(aliyunAccount.ID, 10)
	logs, err = ListOperationLogs(conn, LogFilter{AccountID: accountID, Platform: "aliyun", Limit: 10})
	if err != nil || len(logs) != 1 || logs[0].AliyunAccountID == nil || *logs[0].AliyunAccountID != aliyunAccount.ID {
		t.Fatalf("阿里雲日誌篩選不符: %v %v", logs, err)
	}
	logs, err = ListOperationLogs(conn, LogFilter{Platform: "aliyun", Limit: 10})
	if err != nil || len(logs) != 1 {
		t.Fatalf("阿里雲平台篩選不符: %v %v", logs, err)
	}
	logs, err = ListOperationLogs(conn, LogFilter{Platform: "oci", Limit: 10})
	if err != nil || len(logs) != 0 {
		t.Fatalf("OCI 平台不應含阿里雲日誌: %v %v", logs, err)
	}
}

func TestOCIAccountRegionAndCache(t *testing.T) {
	conn := openTestDB(t)
	id, err := CreateOCIAccount(conn, NewOCIAccount{
		Name: "oci", TenancyOCID: "ocid1.tenancy", UserOCID: "ocid1.user", Fingerprint: "aa:bb",
		Region: "eu-frankfurt-1", CompartmentOCID: "ocid1.tenancy",
		KeyCiphertext: "c", KeyIV: "i", KeyHint: "aa:bb", EncryptionKeyVersion: 1, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ReplaceOCIRegions(conn, id, []Region{
		{Region: "eu-frankfurt-1", RegionKey: "FRA", IsHome: true, Status: "READY"},
	}); err != nil {
		t.Fatal(err)
	}
	regions, err := ListOCIRegions(conn, id)
	if err != nil || len(regions) != 1 || !regions[0].IsHome {
		t.Fatalf("ListOCIRegions: %v %v", regions, err)
	}
	if err := ReplaceOCICache(conn, id, "eu-frankfurt-1", []OCIInstance{
		{ID: "ocid1.instance", DisplayName: "vm", LifecycleState: "RUNNING", Shape: "VM.Standard.A1.Flex"},
	}); err != nil {
		t.Fatal(err)
	}
	cached, cachedAt, err := ListOCICache(conn, id, "")
	if err != nil || len(cached) != 1 || cachedAt == "" {
		t.Fatalf("ListOCICache: %v %q %v", cached, cachedAt, err)
	}
	found, err := FindOCIInstance(conn, "ocid1.instance")
	if err != nil || found == nil || found.AccountID != id {
		t.Fatalf("FindOCIInstance: %v %v", found, err)
	}
}
