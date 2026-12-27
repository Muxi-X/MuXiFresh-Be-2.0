package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"MuXiFresh-Be-2.0/app/userauth/cmd/emailmigrate/migrate"
	"MuXiFresh-Be-2.0/common/infra"
	"MuXiFresh-Be-2.0/common/nacos"

	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/x/mongo/driver/connstring"
)

// 一次性邮箱存量治理命令：把规范化后重复的账号收敛为唯一 keeper（旧账号摘除邮箱
// 并迁移学号），再把全库邮箱域名拍平为小写，供建 email 唯一索引前使用。
// 默认 dry-run，仅加 -apply 才写入；不进任何服务启动路径，由运维手动执行一次。
//
// 用法（DSN 含凭据，不放在命令行参数里，避免 ps 泄露）：
//
//	EMAILMIGRATE_DSN="<mongo uri>[:port]/<db>" go run ./app/userauth/cmd/emailmigrate
//	EMAILMIGRATE_DSN="<mongo uri>[:port]/<db>" go run ./app/userauth/cmd/emailmigrate -apply
//
// 未设置 EMAILMIGRATE_DSN 时回退到 Nacos infra（需能连上 Nacos）。
func main() {
	apply := flag.Bool("apply", false, "真正写入改动；默认只做 dry-run 打印计划")
	dbName := flag.String("db", "", "数据库名；仅在 EMAILMIGRATE_DSN 未带库名时使用，与 DSN 库名冲突时报错")
	flag.Parse()

	dsn, dsnSet := os.LookupEnv("EMAILMIGRATE_DSN")
	url, db, err := resolveTarget(dsn, dsnSet, *dbName)
	if err != nil {
		fmt.Fprintln(os.Stderr, "resolve mongo target:", err)
		os.Exit(1)
	}

	ctx := context.Background()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(url))
	if err != nil {
		fmt.Fprintln(os.Stderr, "connect mongo:", err)
		os.Exit(1)
	}
	defer client.Disconnect(context.Background())

	if !*apply {
		fmt.Println("[dry-run] 仅打印计划，不改动数据。")
	}
	if err := migrate.Run(ctx, client, db, *apply, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "migrate failed:", err)
		os.Exit(1)
	}
	fmt.Println("done.")
}

// resolveTarget 返回治理目标；显式设置 EMAILMIGRATE_DSN 时只连该库（不回显 DSN），
// 未设置时才从 Nacos infra 读取。显式空值不会回退 Nacos，避免意外落到另一套库。
// -db 仅用于补齐 DSN 缺失的库名；与 DSN 内库名不一致时拒绝执行。
func resolveTarget(dsn string, dsnSet bool, dbName string) (string, string, error) {
	if dsnSet {
		dsn = strings.TrimSpace(dsn)
		if dsn == "" {
			return "", "", fmt.Errorf("EMAILMIGRATE_DSN 已设置但不能为空")
		}
		parsed, err := connstring.Parse(dsn)
		if err != nil {
			return "", "", fmt.Errorf("解析 EMAILMIGRATE_DSN 失败: %w", err)
		}
		db := parsed.Database
		if dbName != "" {
			if db != "" && db != dbName {
				return "", "", fmt.Errorf("-db 指定的库名 %q 与 EMAILMIGRATE_DSN 内的库名 %q 冲突", dbName, db)
			}
			db = dbName
		}
		if db == "" {
			return "", "", fmt.Errorf("EMAILMIGRATE_DSN 未包含数据库名，请用 -db 指定")
		}
		return dsn, db, nil
	}

	if dbName != "" {
		return "", "", fmt.Errorf("-db 只能与 EMAILMIGRATE_DSN 一起使用")
	}

	var c infra.Config
	if err := nacos.Load(nacos.Infra(&c)); err != nil {
		return "", "", err
	}
	if c.MongoDB.URL == "" || c.MongoDB.DB == "" {
		return "", "", fmt.Errorf("Nacos infra 缺少 MongoDB.URL 或 DB")
	}
	return c.MongoDB.URL, c.MongoDB.DB, nil
}
