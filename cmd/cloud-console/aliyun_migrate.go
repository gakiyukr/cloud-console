// 一次性資料遷移：把 guard config 中舊式實例的 AK/SK 收斂到 aliyun_accounts。
package main

import (
	"database/sql"
	"fmt"
	"strings"

	guardconfig "github.com/gakiyukr/cloud-console/internal/aliyunguard/config"
	guardcore "github.com/gakiyukr/cloud-console/internal/aliyunguard/guard"
	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func migrateAliyunAccounts(conn *sql.DB, key []byte, paths guardconfig.Paths) {
	guardcore.ConfigLock()
	defer guardcore.ConfigUnlock()
	cfg, err := guardconfig.Load(paths.Config)
	if err != nil {
		return
	}
	users, _ := cfg["users"].([]any)
	if len(users) == 0 {
		return
	}
	accounts, err := store.ListAliyunAccounts(conn)
	if err != nil {
		return
	}
	byAK := map[string]store.AliyunAccount{}
	names := map[string]struct{}{}
	for _, account := range accounts {
		byAK[account.AccessKeyID] = account
		names[account.Name] = struct{}{}
	}
	created, linked := 0, 0
	for _, raw := range users {
		user, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if guardconfig.GetFloat(user, "account_id", 0) > 0 {
			continue
		}
		ak := strings.TrimSpace(guardconfig.GetStr(user, "ak"))
		sk := strings.TrimSpace(guardconfig.GetStr(user, "sk"))
		if ak == "" || sk == "" {
			continue
		}
		account, exists := byAK[ak]
		if !exists {
			region := guardconfig.GetStr(user, "region")
			if region == "" {
				region = "cn-hongkong"
			}
			name := accountNameFor(ak, names)
			ciphertext, iv, err := appcrypto.Encrypt(key, []byte(sk), appcrypto.AliyunAAD)
			if err != nil {
				continue
			}
			createdAccount, err := store.CreateAliyunAccount(conn, name, ak, ciphertext, iv, lastN(sk, 4), region, "", true)
			if err != nil {
				continue
			}
			account = *createdAccount
			byAK[ak] = account
			names[name] = struct{}{}
			created++
		}
		user["account_id"] = account.ID
		linked++
	}
	if linked > 0 {
		if err := guardconfig.Save(paths.Config, cfg); err != nil {
			fmt.Printf("阿里雲帳號遷移：設定回寫失敗: %v\n", err)
			return
		}
	}
	if created > 0 || linked > 0 {
		fmt.Printf("阿里雲帳號遷移完成：新增帳號 %d、綁定實例 %d\n", created, linked)
	}
}

func accountNameFor(ak string, used map[string]struct{}) string {
	base := "阿里雲帳號 " + lastN(ak, 4)
	name := base
	for index := 2; ; index++ {
		if _, exists := used[name]; !exists {
			return name
		}
		name = fmt.Sprintf("%s (%d)", base, index)
	}
}
