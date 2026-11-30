package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Ciryanna/Veyra/internal/store"
)

func TestCatalogModelLifecycle(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	// 非法标识 / 条目被拒绝
	if _, err := st.UpsertCatalogModel(ctx, store.CatalogModel{Slug: "Bad Slug"}); err == nil {
		t.Fatal("非法 slug 应报错")
	}
	if _, err := st.UpsertCatalogModel(ctx, store.CatalogModel{
		Slug: "x", Entries: []store.CatalogEntry{{Kind: "direct", Ref: "no-slash"}},
	}); err == nil {
		t.Fatal("直连条目缺少 provider/model 格式应报错")
	}
	if _, err := st.UpsertCatalogModel(ctx, store.CatalogModel{
		Slug: "x", Entries: []store.CatalogEntry{{Kind: "weird", Ref: "a"}},
	}); err == nil {
		t.Fatal("未知条目类型应报错")
	}

	flash, err := st.UpsertCatalogModel(ctx, store.CatalogModel{
		Slug: "deepseek-v4.1-flash", Name: "DeepSeek V4.1 Flash", Vendor: "DeepSeek",
		Description: "高性价比", Enabled: true, SortOrder: 10,
		Entries: []store.CatalogEntry{
			{Kind: "route", Ref: "deepseek-v4.1-flash"},
			{Kind: "direct", Ref: "tokenplus/deepseek-v4.1-flash-1017"},
			{Kind: "direct", Ref: "tokenplus/deepseek-v4.1-flash-1017"}, // 重复项被去重
		},
	})
	if err != nil {
		t.Fatalf("创建目录模型失败: %v", err)
	}
	if len(flash.Entries) != 2 || !flash.Enabled || flash.Vendor != "DeepSeek" {
		t.Fatalf("目录模型字段异常: %+v", flash)
	}

	pro, err := st.UpsertCatalogModel(ctx, store.CatalogModel{
		Slug: "deepseek-v4-pro", Name: "DeepSeek V4 Pro", Enabled: true, SortOrder: 20,
		// 把 flash 下的直连「移动」到 pro 下
		Entries: []store.CatalogEntry{{Kind: "direct", Ref: "tokenplus/deepseek-v4.1-flash-1017"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pro.Entries) != 1 {
		t.Fatalf("pro 应拿到被移动的条目: %+v", pro.Entries)
	}
	flash, err = st.GetCatalogModel(ctx, "deepseek-v4.1-flash")
	if err != nil || len(flash.Entries) != 1 || flash.Entries[0].Kind != "route" {
		t.Fatalf("条目被移走后 flash 只应剩路由: %+v err=%v", flash.Entries, err)
	}

	// 更新：整体替换条目、改名、禁用
	flash, err = st.UpsertCatalogModel(ctx, store.CatalogModel{
		Slug: "deepseek-v4.1-flash", Name: "DSV4.1 Flash", Enabled: false, SortOrder: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if flash.Name != "DSV4.1 Flash" || flash.Enabled || len(flash.Entries) != 0 {
		t.Fatalf("更新后字段异常: %+v", flash)
	}

	list, err := st.ListCatalogModels(ctx)
	if err != nil || len(list) != 2 || list[0].Slug != "deepseek-v4.1-flash" {
		t.Fatalf("应按 sort_order 排序: %+v err=%v", list, err)
	}

	// 删除级联条目，目标可重新被归类
	if err := st.DeleteCatalogModel(ctx, "deepseek-v4-pro"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteCatalogModel(ctx, "deepseek-v4-pro"); !errors.Is(err, store.ErrCatalogModelNotFound) {
		t.Fatalf("重复删除应返回 ErrCatalogModelNotFound，实际 %v", err)
	}
	if _, err := st.UpsertCatalogModel(ctx, store.CatalogModel{
		Slug: "again", Enabled: true,
		Entries: []store.CatalogEntry{{Kind: "direct", Ref: "tokenplus/deepseek-v4.1-flash-1017"}},
	}); err != nil {
		t.Fatalf("删除原模型后条目应可重新归类: %v", err)
	}
}
