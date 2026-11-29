// Command veyra 是 Veyra 自用 BYOK LLM 网关的单二进制入口与 CLI 配置面。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/Ciryanna/Veyra/internal/config"
	"github.com/Ciryanna/Veyra/internal/httpapi"
	"github.com/Ciryanna/Veyra/internal/provider"
	"github.com/Ciryanna/Veyra/internal/store"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printUsage(stdout)
		return nil
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		return err
	}

	// 副机（worker）完全无库无盘运行：绝不初始化 SQLite，也不需要 VEYRA_CRYPTO_KEY。
	if args[0] == "serve" && cfg.Role == config.RoleWorker {
		return runWorkerServe(ctx, cfg, stderr)
	}

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.SetCryptoKey(cfg.CryptoKey); err != nil {
		return err
	}
	if err := st.Migrate(ctx); err != nil {
		return err
	}

	switch args[0] {
	case "serve":
		return runServe(ctx, cfg, st, stderr)
	case "node":
		return runNode(ctx, st, args[1:], stdout)
	case "provider":
		return runProvider(ctx, st, args[1:], stdout)
	case "model":
		return runModel(ctx, st, args[1:], stdout)
	case "route":
		return runRoute(ctx, st, args[1:], stdout)
	case "team":
		return runTeam(ctx, st, args[1:], stdout)
	case "vkey":
		return runVKey(ctx, st, args[1:], stdout)
	case "dim":
		return runDim(ctx, st, args[1:], stdout)
	case "usage":
		return runUsage(ctx, st, args[1:], stdout)
	case "crypto":
		return runCrypto(ctx, st, args[1:], stdout)
	default:
		printUsage(stderr)
		return fmt.Errorf("未知子命令 %q", args[0])
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `Veyra — 自用 BYOK LLM 网关

用法:
  veyra serve
  veyra node add --id ID --name N [--desc D] [--internal-url U] [--public-url U] [--ingress]
  veyra node list|rotate-token|remove
  veyra provider add --name N [--kind K] --base-url U [--api-key K] [--node ID] [--region R]
  veyra provider list|enable|disable|remove
  veyra model add --provider P --name N [--upstream U] [--price-in F] [--price-out F]
  veyra model list|enable|disable|remove
  veyra route add --name N [--kind K] [--strategy priority|weighted] [--desc D] --target P/M[:prio[:weight]]
  veyra route list|enable|disable|remove
  veyra team add --name N [--desc D] [--budget-daily F] [--budget-weekly F] [--budget-monthly F] [--budget-total F] [--allow R1,R2]
  veyra team list|remove
  veyra team portal enable|reset-password|reset-totp|disable|revoke|remove --name N [--password P]
  veyra vkey add --team T --app A [--purpose P] [--budget-daily F] [--budget-weekly F] [--budget-monthly F] [--budget-total F]
  veyra vkey budget --app T/A [--budget-daily F] [--budget-weekly F] [--budget-monthly F] [--budget-total F]
  veyra vkey list [--team T] | rotate|remove
  veyra dim add --key K [--label L] [--desc D]
  veyra dim list|enable|disable|remove
  veyra usage [--by team|vkey|provider|dim:K] [--team T] [--dim-key K --dim-value V] [--since 24h|7d|30d] [--export FILE|-]
  veyra crypto migrate`)
}

func newLogger(env string, w io.Writer) *slog.Logger {
	if env == "dev" {
		return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

type namedHTTPServer struct {
	surface string
	srv     *http.Server
}

func newGatewayHTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second, // 只管请求侧；响应写不受限
		// WriteTimeout 必须为 0：SSE 长流按 chunk 间隔计时，整体写超时会掐断正常会话。
		WriteTimeout: 0,
		IdleTimeout:  120 * time.Second,
	}
}

func serveHTTPServers(sigCtx context.Context, servers []namedHTTPServer, log *slog.Logger, cfg config.Config, dbInfo string, onShutdown func()) error {
	errCh := make(chan error, len(servers))
	for _, entry := range servers {
		go func(s *http.Server, surf string) {
			log.Info("Veyra 启动", "listen", s.Addr, "surface", surf, "role", cfg.Role, "node", cfg.NodeID, "db", dbInfo)
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- fmt.Errorf("%s (%s): %w", surf, s.Addr, err)
				return
			}
			errCh <- nil
		}(entry.srv, entry.surface)
	}

	select {
	case err := <-errCh:
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, entry := range servers {
			_ = entry.srv.Shutdown(shutCtx)
		}
		if onShutdown != nil {
			onShutdown()
		}
		return err
	case <-sigCtx.Done():
		log.Info("收到退出信号，正在优雅停机...")
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var firstErr error
		for _, entry := range servers {
			if err := entry.srv.Shutdown(shutCtx); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("优雅停机失败 (%s): %w", entry.srv.Addr, err)
			}
		}
		for range servers {
			if err := <-errCh; err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if onShutdown != nil {
			onShutdown()
		}
		return firstErr
	}
}

func runServe(ctx context.Context, cfg config.Config, st *store.Store, logOut io.Writer) error {
	log := newLogger(cfg.Env, logOut)
	if cfg.InternalURL != "" {
		if err := st.SyncHubInternalURL(ctx, cfg.InternalURL); err != nil {
			log.Warn("同步主机内网地址失败", "err", err)
		}
	}
	srv := httpapi.New(httpapi.Options{
		Store:       st,
		NodeID:      cfg.NodeID,
		Log:         log,
		AdminToken:  cfg.AdminToken,
		EgressURL:   cfg.EgressURL,
		EgressKey:   cfg.EgressKey,
		CBThreshold: cfg.CBThreshold,
		CBCooldown:  cfg.CBCooldown,
		RetryMax:    cfg.RetryMax,
	})

	var servers []namedHTTPServer
	if cfg.AdminListenAddr != "" {
		// 双监听面物理隔离：公网口仅挂 LLM 代理 + 团队门户；内网/Tailscale 口独享超管控制台、/admin/api/* 与 /internal/*。
		servers = append(servers,
			namedHTTPServer{surface: "public-gateway+portal", srv: newGatewayHTTPServer(cfg.ListenAddr, srv.PublicHandler())},
			namedHTTPServer{surface: "internal-admin+cluster", srv: newGatewayHTTPServer(cfg.AdminListenAddr, srv.AdminHandler())},
		)
	} else {
		servers = append(servers, namedHTTPServer{surface: "combined", srv: newGatewayHTTPServer(cfg.ListenAddr, srv.Handler())})
	}

	sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go srv.StartNodeProber(sigCtx, 15*time.Second)

	return serveHTTPServers(sigCtx, servers, log, cfg, cfg.DBPath, nil)
}

func runWorkerServe(ctx context.Context, cfg config.Config, logOut io.Writer) error {
	log := newLogger(cfg.Env, logOut)
	wr := httpapi.NewWorkerRuntime(cfg.NodeID, cfg.HubURL, cfg.NodeToken, cfg.InternalURL, cfg.SyncInterval, log)
	srv := httpapi.New(httpapi.Options{
		Worker:      wr,
		NodeID:      cfg.NodeID,
		Log:         log,
		CBThreshold: cfg.CBThreshold,
		CBCooldown:  cfg.CBCooldown,
		RetryMax:    cfg.RetryMax,
	})

	initCtx, initCancel := context.WithTimeout(ctx, 10*time.Second)
	if err := wr.SyncOnce(initCtx); err != nil {
		log.Warn("启动时首次同步主机快照失败，将在后台继续重试", "hub", cfg.HubURL, "node", cfg.NodeID, "err", err)
	}
	initCancel()

	var servers []namedHTTPServer
	servers = append(servers, namedHTTPServer{
		surface: "worker-internal",
		srv:     newGatewayHTTPServer(cfg.InternalListenAddr, srv.WorkerInternalHandler()),
	})
	if cfg.ListenAddr != "" {
		servers = append(servers, namedHTTPServer{
			surface: "worker-public-ingress",
			srv:     newGatewayHTTPServer(cfg.ListenAddr, srv.WorkerPublicHandler()),
		})
	}

	sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	syncDone := make(chan struct{})
	go func() {
		defer close(syncDone)
		wr.Start(sigCtx)
	}()

	return serveHTTPServers(sigCtx, servers, log, cfg, "stateless-memory", func() {
		stop()
		<-syncDone
	})
}

func runProvider(ctx context.Context, st *store.Store, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("provider 需要子命令: add|list|enable|disable|remove")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("provider add", flag.ContinueOnError)
		name := fs.String("name", "", "provider 路由名")
		kind := fs.String("kind", "openai-compat", "协议类型: openai-compat|anthropic|gemini|systemone")
		baseURL := fs.String("base-url", "", "上游 Base URL")
		apiKey := fs.String("api-key", "", "上游 API Key（也可通过 VEYRA_UPSTREAM_KEY 传入）")
		nodeID := fs.String("node", store.HubNodeID, "出站节点 ID（默认 node-1 主机）")
		region := fs.String("region", "", "区域: domestic|overseas（留空时按节点自动判定）")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		*name = strings.TrimSpace(*name)
		*baseURL = provider.TrimBaseURL(*baseURL)
		*nodeID = strings.ToLower(strings.TrimSpace(*nodeID))
		if *nodeID == "" {
			*nodeID = store.HubNodeID
		}
		if *apiKey == "" {
			*apiKey = strings.TrimSpace(os.Getenv("VEYRA_UPSTREAM_KEY"))
		}
		if *name == "" || *baseURL == "" || *apiKey == "" {
			return fmt.Errorf("--name、--base-url、--api-key（或 VEYRA_UPSTREAM_KEY）均必填")
		}
		switch *kind {
		case "openai-compat", "anthropic", "gemini", "systemone":
		default:
			return fmt.Errorf("--kind 只接受 openai-compat|anthropic|gemini|systemone")
		}
		if *region == "" {
			if *nodeID == store.HubNodeID {
				*region = "domestic"
			} else {
				*region = "overseas"
			}
		}
		if *region != "domestic" && *region != "overseas" {
			return fmt.Errorf("--region 只接受 domestic|overseas")
		}
		p, err := st.UpsertProvider(ctx, store.Provider{
			Name: *name, Kind: *kind, BaseURL: *baseURL, APIKey: *apiKey, Region: *region, NodeID: *nodeID, Enabled: true,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已登记 provider %s (%s, 节点=%s, %s)\n", p.Name, p.Kind, p.NodeID, p.Region)
		return nil

	case "list":
		ps, err := st.ListProviders(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tKIND\tNODE\tREGION\tENABLED\tBASE_URL")
		for _, p := range ps {
			nid := p.NodeID
			if nid == "" {
				nid = store.HubNodeID
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%v\t%s\n", p.Name, p.Kind, nid, p.Region, p.Enabled, p.BaseURL)
		}
		return tw.Flush()

	case "enable", "disable":
		name, err := parseTargetArg("provider "+args[0], "name", args[1:])
		if err != nil {
			return fmt.Errorf("用法: veyra provider %s <name> 或 --name <name>", args[0])
		}
		return st.SetProviderEnabled(ctx, name, args[0] == "enable")

	case "remove":
		name, err := parseTargetArg("provider remove", "name", args[1:])
		if err != nil {
			return fmt.Errorf("用法: veyra provider remove <name> 或 --name <name>")
		}
		return st.DeleteProvider(ctx, name)

	default:
		return fmt.Errorf("未知 provider 子命令 %q", args[0])
	}
}

func runModel(ctx context.Context, st *store.Store, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("model 需要子命令: add|list|remove")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("model add", flag.ContinueOnError)
		prov := fs.String("provider", "", "provider 名")
		name := fs.String("name", "", "对外模型名")
		upstream := fs.String("upstream", "", "上游模型名（默认同 --name）")
		priceIn := fs.Float64("price-in", 0, "输入单价 USD/百万 token")
		priceOut := fs.Float64("price-out", 0, "输出单价 USD/百万 token")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(*prov) == "" || strings.TrimSpace(*name) == "" {
			return fmt.Errorf("--provider 与 --name 必填")
		}
		m, err := st.UpsertModel(ctx, store.ModelInput{
			Provider:      strings.TrimSpace(*prov),
			Name:          strings.TrimSpace(*name),
			UpstreamModel: strings.TrimSpace(*upstream),
			PriceInNano:   store.USDPerMtokToNano(*priceIn),
			PriceOutNano:  store.USDPerMtokToNano(*priceOut),
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已登记模型 %s/%s -> %s\n", m.ProviderName, m.Name, m.UpstreamModel)
		return nil

	case "list":
		ms, err := st.ListModels(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "MODEL\tUPSTREAM\tPRICE_IN($/M)\tPRICE_OUT($/M)")
		for _, m := range ms {
			fmt.Fprintf(tw, "%s/%s\t%s\t%.4f\t%.4f\n",
				m.ProviderName, m.Name, m.UpstreamModel,
				store.NanoToUSD(m.PriceInNano*1e6), store.NanoToUSD(m.PriceOutNano*1e6))
		}
		return tw.Flush()

	case "enable", "disable":
		fs := flag.NewFlagSet("model "+args[0], flag.ContinueOnError)
		prov := fs.String("provider", "", "provider 名")
		name := fs.String("name", "", "模型名")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(*prov) == "" || strings.TrimSpace(*name) == "" {
			return fmt.Errorf("--provider 与 --name 必填")
		}
		return st.SetModelEnabled(ctx, strings.TrimSpace(*prov), strings.TrimSpace(*name), args[0] == "enable")

	case "remove":
		fs := flag.NewFlagSet("model remove", flag.ContinueOnError)
		prov := fs.String("provider", "", "provider 名")
		name := fs.String("name", "", "模型名")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(*prov) == "" || strings.TrimSpace(*name) == "" {
			return fmt.Errorf("--provider 与 --name 必填")
		}
		return st.DeleteModel(ctx, strings.TrimSpace(*prov), strings.TrimSpace(*name))

	default:
		return fmt.Errorf("未知 model 子命令 %q", args[0])
	}
}

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }
func (s *stringListFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		if p := strings.TrimSpace(part); p != "" {
			*s = append(*s, p)
		}
	}
	return nil
}

func runRoute(ctx context.Context, st *store.Store, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("route 需要子命令: add|list|enable|disable|remove")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("route add", flag.ContinueOnError)
		name := fs.String("name", "", "虚拟路由名（如 cn-deepseek、free）")
		kind := fs.String("kind", "openai-compat", "协议类型: openai-compat|anthropic|gemini|systemone")
		strategy := fs.String("strategy", "priority", "路由策略: priority|weighted")
		desc := fs.String("desc", "", "路由备注")
		var rawTargets stringListFlag
		fs.Var(&rawTargets, "target", "候选目标 P/M[:priority[:weight]]（可多次指定或逗号分隔）")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(*name) == "" || len(rawTargets) == 0 {
			return fmt.Errorf("--name 与至少一个 --target 必填")
		}
		targets := make([]store.RouteTarget, 0, len(rawTargets))
		for i, spec := range rawTargets {
			prov, rest, ok := strings.Cut(spec, "/")
			if !ok || prov == "" || rest == "" {
				return fmt.Errorf("无效 --target %q，格式应为 provider/model[:priority[:weight]]", spec)
			}
			parts := strings.Split(rest, ":")
			modelName := parts[0]
			prio := i + 1
			weight := 1
			if len(parts) >= 2 && parts[1] != "" {
				n, err := strconv.Atoi(parts[1])
				if err != nil || n <= 0 {
					return fmt.Errorf("无效 priority %q", parts[1])
				}
				prio = n
			}
			if len(parts) >= 3 && parts[2] != "" {
				n, err := strconv.Atoi(parts[2])
				if err != nil || n <= 0 {
					return fmt.Errorf("无效 weight %q", parts[2])
				}
				weight = n
			}
			targets = append(targets, store.RouteTarget{
				ProviderName: prov, ModelName: modelName, Priority: prio, Weight: weight, Enabled: true,
			})
		}
		rt, err := st.UpsertRoute(ctx, store.Route{
			Name: *name, Kind: *kind, Strategy: *strategy, Description: *desc, Targets: targets,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已配置路由 %s (%s, %s, %d 个目标)\n", rt.Name, rt.Kind, rt.Strategy, len(rt.Targets))
		return nil

	case "list":
		routes, err := st.ListRoutes(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ROUTE\tKIND\tSTRATEGY\tENABLED\tTARGETS")
		for _, rt := range routes {
			ts := make([]string, len(rt.Targets))
			for i, t := range rt.Targets {
				ts[i] = fmt.Sprintf("%s/%s(p%d,w%d)", t.ProviderName, t.ModelName, t.Priority, t.Weight)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%v\t%s\n", rt.Name, rt.Kind, rt.Strategy, rt.Enabled, strings.Join(ts, " -> "))
		}
		return tw.Flush()

	case "enable", "disable":
		name, err := parseTargetArg("route "+args[0], "name", args[1:])
		if err != nil {
			return fmt.Errorf("用法: veyra route %s <name> 或 --name <name>", args[0])
		}
		return st.SetRouteEnabled(ctx, name, args[0] == "enable")

	case "remove":
		name, err := parseTargetArg("route remove", "name", args[1:])
		if err != nil {
			return fmt.Errorf("用法: veyra route remove <name> 或 --name <name>")
		}
		return st.DeleteRoute(ctx, name)

	default:
		return fmt.Errorf("未知 route 子命令 %q", args[0])
	}
}

func runTeam(ctx context.Context, st *store.Store, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("team 需要子命令: add|list|remove")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("team add", flag.ContinueOnError)
		name := fs.String("name", "", "团队/应用组名")
		desc := fs.String("desc", "", "团队备注说明")
		bDaily := fs.Float64("budget-daily", 0, "团队每日共享预算上限（美元，0=不限）")
		bWeekly := fs.Float64("budget-weekly", 0, "团队每周共享预算上限（美元，0=不限）")
		bMonthly := fs.Float64("budget-monthly", 0, "团队每月共享预算上限（美元，0=不限）")
		bTotal := fs.Float64("budget-total", 0, "团队累计共享预算上限（美元，0=不限）")
		var allow stringListFlag
		fs.Var(&allow, "allow", "允许访问的路由或模型（逗号分隔，空=不限，如 free,cn-deepseek,deepseek/*）")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(*name) == "" {
			return fmt.Errorf("--name 必填")
		}
		if *bDaily < 0 || *bWeekly < 0 || *bMonthly < 0 || *bTotal < 0 {
			return fmt.Errorf("团队预算上限不能为负数")
		}
		t, err := st.UpsertTeam(ctx, store.Team{
			Name:        *name,
			Description: *desc,
			Budgets: store.VKeyBudgets{
				DailyNano:   store.USDToNano(*bDaily),
				WeeklyNano:  store.USDToNano(*bWeekly),
				MonthlyNano: store.USDToNano(*bMonthly),
				TotalNano:   store.USDToNano(*bTotal),
			},
			AllowedModels: []string(allow),
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已登记团队 %s（daily=$%.4f, weekly=$%.4f, monthly=$%.4f, total=$%.4f）\n",
			t.Name,
			store.NanoToUSD(t.Budgets.DailyNano),
			store.NanoToUSD(t.Budgets.WeeklyNano),
			store.NanoToUSD(t.Budgets.MonthlyNano),
			store.NanoToUSD(t.Budgets.TotalNano))
		return nil

	case "list":
		teams, err := st.ListTeams(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "TEAM\tKEYS\tDAILY($)\tWEEKLY($)\tMONTHLY($)\tTOTAL($)\tDESCRIPTION")
		for _, t := range teams {
			fmt.Fprintf(tw, "%s\t%d/%d\t%.4f/%.4f\t%.4f/%.4f\t%.4f/%.4f\t%.4f/%.4f\t%s\n",
				t.Name, t.ActiveKeyCount, t.KeyCount,
				store.NanoToUSD(t.Spent.DailyNano), store.NanoToUSD(t.Budgets.DailyNano),
				store.NanoToUSD(t.Spent.WeeklyNano), store.NanoToUSD(t.Budgets.WeeklyNano),
				store.NanoToUSD(t.Spent.MonthlyNano), store.NanoToUSD(t.Budgets.MonthlyNano),
				store.NanoToUSD(t.Spent.TotalNano), store.NanoToUSD(t.Budgets.TotalNano),
				t.Description)
		}
		return tw.Flush()

	case "remove":
		name, err := parseTargetArg("team remove", "name", args[1:])
		if err != nil {
			return fmt.Errorf("用法: veyra team remove <name> 或 --name <name>")
		}
		return st.DeleteTeam(ctx, name)

	case "portal":
		return runTeamPortal(ctx, st, args[1:], stdout)

	default:
		return fmt.Errorf("未知 team 子命令 %q", args[0])
	}
}

func runTeamPortal(ctx context.Context, st *store.Store, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("team portal 需要子命令: enable|reset-password|reset-totp|disable|revoke|remove")
	}
	sub := args[0]
	fs := flag.NewFlagSet("team portal "+sub, flag.ContinueOnError)
	name := fs.String("name", "", "团队名")
	password := fs.String("password", "", "自定义初始密码（留空则自动生成高熵密码）")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	teamName := strings.TrimSpace(*name)
	if teamName == "" && fs.NArg() > 0 {
		teamName = strings.TrimSpace(fs.Arg(0))
	}
	if teamName == "" {
		return fmt.Errorf("缺少团队名，请传 --name <team>")
	}
	switch sub {
	case "enable":
		pwd, secret, status, err := st.EnableTeamPortal(ctx, teamName, *password)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已为团队 %s 开通公网门户登录\n初始密码=%s\nTOTP密钥=%s\notpauth_uri=%s\n（密码与 TOTP 密钥仅显示这一次，请交付给团队负责人扫码绑定；登录强制校验团队名 + 密码 + 6 位 OTP）\n",
			status.TeamName, pwd, secret, store.BuildOTPAuthURI("Veyra", status.TeamName, secret))
		return nil
	case "reset-password":
		pwd, status, err := st.ResetTeamPortalPassword(ctx, teamName, *password)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已重置团队 %s 门户密码（旧会话已全部吊销）\n新密码=%s\n（明文密码仅显示这一次）\n",
			status.TeamName, pwd)
		return nil
	case "reset-totp":
		secret, status, err := st.ResetTeamPortalTOTP(ctx, teamName)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已重置团队 %s 的 OTP 密钥（旧会话已全部吊销）\n新TOTP密钥=%s\notpauth_uri=%s\n（仅显示这一次，请让团队重新扫描导入验证器）\n",
			status.TeamName, secret, store.BuildOTPAuthURI("Veyra", status.TeamName, secret))
		return nil
	case "disable":
		status, err := st.SetTeamPortalEnabled(ctx, teamName, false)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已停用团队 %s 的门户登录并吊销全部活跃会话\n", status.TeamName)
		return nil
	case "revoke":
		n, err := st.RevokeTeamPortalSessions(ctx, teamName)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已吊销团队 %s 的 %d 个活跃门户会话\n", teamName, n)
		return nil
	case "remove":
		if err := st.DeleteTeamPortal(ctx, teamName); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已移除团队 %s 的门户登录账号\n", teamName)
		return nil
	default:
		return fmt.Errorf("未知 team portal 子命令 %q", sub)
	}
}

func runVKey(ctx context.Context, st *store.Store, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("vkey 需要子命令: add|budget|list|rotate|remove")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("vkey add", flag.ContinueOnError)
		team := fs.String("team", "", "所属团队名（必填，不允许孤立 Key）")
		app := fs.String("app", "", "团队内 Key 名称（如 prod、test）")
		purpose := fs.String("purpose", "", "细分用途标签（如 生产、测试、开发）")
		bDaily := fs.Float64("budget-daily", 0, "每日预算上限（美元，0=不限）")
		bWeekly := fs.Float64("budget-weekly", 0, "每周预算上限（美元，0=不限）")
		bMonthly := fs.Float64("budget-monthly", 0, "每月预算上限（美元，0=不限）")
		bTotal := fs.Float64("budget-total", 0, "累计预算上限（美元，0=不限）")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(*team) == "" {
			return fmt.Errorf("--team 必填（虚拟 Key 必须归属一个团队）")
		}
		if strings.TrimSpace(*app) == "" {
			return fmt.Errorf("--app 必填")
		}
		if *bDaily < 0 || *bWeekly < 0 || *bMonthly < 0 || *bTotal < 0 {
			return fmt.Errorf("预算上限不能为负数")
		}
		key, v, err := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{
			TeamName: *team,
			Label:    *app,
			Purpose:  *purpose,
			Budgets: store.VKeyBudgets{
				DailyNano:   store.USDToNano(*bDaily),
				WeeklyNano:  store.USDToNano(*bWeekly),
				MonthlyNano: store.USDToNano(*bMonthly),
				TotalNano:   store.USDToNano(*bTotal),
			},
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "app=%s\nvkey=%s\n（明文仅显示这一次，请妥善保存）\n", v.AppName, key)
		return nil

	case "budget":
		fs := flag.NewFlagSet("vkey budget", flag.ContinueOnError)
		app := fs.String("app", "", "完整 Key 标识（<team>/<label>）")
		bDaily := fs.Float64("budget-daily", 0, "每日预算上限（美元，0=不限）")
		bWeekly := fs.Float64("budget-weekly", 0, "每周预算上限（美元，0=不限）")
		bMonthly := fs.Float64("budget-monthly", 0, "每月预算上限（美元，0=不限）")
		bTotal := fs.Float64("budget-total", 0, "累计预算上限（美元，0=不限）")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(*app) == "" {
			return fmt.Errorf("--app 必填")
		}
		if *bDaily < 0 || *bWeekly < 0 || *bMonthly < 0 || *bTotal < 0 {
			return fmt.Errorf("预算上限不能为负数")
		}
		b := store.VKeyBudgets{
			DailyNano:   store.USDToNano(*bDaily),
			WeeklyNano:  store.USDToNano(*bWeekly),
			MonthlyNano: store.USDToNano(*bMonthly),
			TotalNano:   store.USDToNano(*bTotal),
		}
		if err := st.UpdateVKeyBudgets(ctx, *app, b); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已更新 %s 预算: daily=$%.4f, weekly=$%.4f, monthly=$%.4f, total=$%.4f\n",
			*app, *bDaily, *bWeekly, *bMonthly, *bTotal)
		return nil

	case "list":
		fs := flag.NewFlagSet("vkey list", flag.ContinueOnError)
		team := fs.String("team", "", "按团队筛选（空=全部）")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		vs, err := st.ListVKeysByTeam(ctx, *team)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "APP\tTEAM\tPURPOSE\tPREFIX\tDAILY($)\tWEEKLY($)\tMONTHLY($)\tTOTAL($)")
		for _, v := range vs {
			pur := v.Purpose
			if pur == "" {
				pur = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%.4f\t%.4f\t%.4f\t%.4f\n",
				v.AppName, v.TeamName, pur, v.KeyPrefix,
				store.NanoToUSD(v.Budgets.DailyNano),
				store.NanoToUSD(v.Budgets.WeeklyNano),
				store.NanoToUSD(v.Budgets.MonthlyNano),
				store.NanoToUSD(v.Budgets.TotalNano))
		}
		return tw.Flush()

	case "rotate":
		app, err := parseTargetArg("vkey rotate", "app", args[1:])
		if err != nil {
			return fmt.Errorf("用法: veyra vkey rotate <team/name> 或 --app <team/name>")
		}
		key, v, err := st.RotateVKey(ctx, app)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已轮换 %s（旧密钥立即失效）\nvkey=%s\n（明文仅显示这一次，请妥善保存）\n", v.AppName, key)
		return nil

	case "remove":
		app, err := parseTargetArg("vkey remove", "app", args[1:])
		if err != nil {
			return fmt.Errorf("用法: veyra vkey remove <app> 或 --app <app>")
		}
		return st.DeleteVKey(ctx, app)

	default:
		return fmt.Errorf("未知 vkey 子命令 %q", args[0])
	}
}

func parseTargetArg(cmdName, flagName string, args []string) (string, error) {
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	v := fs.String(flagName, "", "")
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if s := strings.TrimSpace(*v); s != "" {
		return s, nil
	}
	if fs.NArg() > 0 {
		if s := strings.TrimSpace(fs.Arg(0)); s != "" {
			return s, nil
		}
	}
	return "", fmt.Errorf("缺少目标参数")
}

func runCrypto(ctx context.Context, st *store.Store, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("crypto 需要子命令: migrate")
	}
	switch args[0] {
	case "migrate":
		migrated, skipped, err := st.MigrateProviderKeys(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "加密迁移完成: 新加密 %d 个，已加密跳过 %d 个\n", migrated, skipped)
		return nil
	default:
		return fmt.Errorf("未知 crypto 子命令 %q", args[0])
	}
}

func runDim(ctx context.Context, st *store.Store, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("dim 需要子命令: add|list|enable|disable|remove")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("dim add", flag.ContinueOnError)
		key := fs.String("key", "", "维度标识（小写字母/数字/短横线，如 user、feature）")
		label := fs.String("label", "", "展示名（如 用户、功能模块）")
		desc := fs.String("desc", "", "说明（可选）")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		d, err := st.UpsertDimension(ctx, store.UsageDimension{
			Key:         *key,
			Label:       *label,
			Description: *desc,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已登记维度 %s（展示名=%s，请求头=%s）\n", d.Key, d.Label, d.HeaderName())
		return nil

	case "list":
		dims, err := st.ListDimensions(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "KEY\tLABEL\tHEADER\tENABLED\tDESCRIPTION")
		for _, d := range dims {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%v\t%s\n", d.Key, d.Label, d.HeaderName(), d.Enabled, d.Description)
		}
		return tw.Flush()

	case "enable", "disable":
		key, err := parseTargetArg("dim "+args[0], "key", args[1:])
		if err != nil {
			return fmt.Errorf("用法: veyra dim %s <key> 或 --key <key>", args[0])
		}
		return st.SetDimensionEnabled(ctx, key, args[0] == "enable")

	case "remove":
		key, err := parseTargetArg("dim remove", "key", args[1:])
		if err != nil {
			return fmt.Errorf("用法: veyra dim remove <key> 或 --key <key>")
		}
		return st.DeleteDimension(ctx, key)

	default:
		return fmt.Errorf("未知 dim 子命令 %q", args[0])
	}
}

func runUsage(ctx context.Context, st *store.Store, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("usage", flag.ContinueOnError)
	by := fs.String("by", "vkey", "聚合维度: team|vkey|provider|dim:<key>")
	team := fs.String("team", "", "按团队筛选（空=全部）")
	dimKey := fs.String("dim-key", "", "按登记维度下钻筛选的 key（如 user）")
	dimValue := fs.String("dim-value", "", "按登记维度下钻筛选的值（如 alice）")
	since := fs.String("since", "", "时间窗口，如 24h|7d|30d（空=全量）")
	exportPath := fs.String("export", "", "导出明细 CSV 到指定文件（- 表示标准输出）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sinceMs, err := parseSinceMillis(*since)
	if err != nil {
		return err
	}
	filter := store.UsageFilter{
		Since:    sinceMs,
		Team:     *team,
		DimKey:   *dimKey,
		DimValue: *dimValue,
	}
	if p := strings.TrimSpace(*exportPath); p != "" {
		details, err := st.ListUsageEventsWithFilter(ctx, filter)
		if err != nil {
			return err
		}
		dims, err := st.ListDimensions(ctx)
		if err != nil {
			return err
		}
		dimKeys := make([]string, 0, len(dims))
		for _, d := range dims {
			dimKeys = append(dimKeys, d.Key)
		}
		if p == "-" {
			return store.WriteUsageCSVWithDimensions(stdout, details, dimKeys)
		}
		f, err := os.Create(p)
		if err != nil {
			return fmt.Errorf("创建导出文件 %s: %w", p, err)
		}
		if err := store.WriteUsageCSVWithDimensions(f, details, dimKeys); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return fmt.Errorf("关闭导出文件 %s: %w", p, err)
		}
		fmt.Fprintf(stdout, "已导出 %d 条用量明细至 %s\n", len(details), p)
		return nil
	}
	var rows []store.UsageRow
	switch {
	case *by == "team":
		rows, err = st.UsageByTeamWithFilter(ctx, filter)
	case *by == "vkey":
		rows, err = st.UsageByVKeyWithFilter(ctx, filter)
	case *by == "provider":
		rows, err = st.UsageByProviderWithFilter(ctx, filter)
	case strings.HasPrefix(*by, "dim:"):
		dk := strings.TrimSpace(strings.TrimPrefix(*by, "dim:"))
		if dk == "" {
			return fmt.Errorf("--by dim:<key> 缺少维度 key")
		}
		rows, err = st.UsageByDimension(ctx, dk, filter)
	default:
		return fmt.Errorf("--by 只接受 team|vkey|provider|dim:<key>")
	}
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "LABEL\tREQUESTS\tIN_TOK\tOUT_TOK\tERRORS\tAVG_MS\tCOST($)")
	for _, r := range rows {
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%.6f\n",
			r.Label, r.Requests, r.InputTokens, r.OutputTokens, r.ErrorCount, r.AvgDurationMs, store.NanoToUSD(r.CostNano))
	}
	return tw.Flush()
}

func parseSinceMillis(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if n := len(s); n > 1 && (s[n-1] == 'd' || s[n-1] == 'D') {
		days, err := strconv.Atoi(s[:n-1])
		if err != nil || days <= 0 {
			return 0, fmt.Errorf("无效时间窗口 %q", s)
		}
		return time.Now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli(), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("无效时间窗口 %q", s)
	}
	return time.Now().Add(-d).UnixMilli(), nil
}

func runNode(ctx context.Context, st *store.Store, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("node 需要子命令: add|list|rotate-token|remove")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("node add", flag.ContinueOnError)
		id := fs.String("id", "", "节点 ID（如 node-2、jp-edge）")
		name := fs.String("name", "", "节点显示名称（如 二号机 · 日本）")
		desc := fs.String("desc", "", "备注说明")
		internalURL := fs.String("internal-url", "", "Tailscale 内网基址，如 http://100.64.0.2:9090")
		publicURL := fs.String("public-url", "", "对外业务接入基址备注（可选）")
		ingress := fs.Bool("ingress", false, "是否开启对外 API 接入")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		tok, n, err := st.CreateWorkerNode(ctx, store.CreateNodeInput{
			ID:             *id,
			Name:           *name,
			Description:    *desc,
			InternalURL:    *internalURL,
			PublicURL:      *publicURL,
			IngressEnabled: *ingress,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已创建副机节点 %s (%s)\n", n.ID, n.Name)
		fmt.Fprintf(stdout, "节点令牌（仅显示一次，请妥善保存）: %s\n", tok)
		fmt.Fprintf(stdout, "副机启动示例环境变量:\n")
		fmt.Fprintf(stdout, "  VEYRA_ROLE=worker VEYRA_NODE_ID=%s VEYRA_HUB_URL=http://<hub-tailscale-ip>:8081 VEYRA_NODE_TOKEN=%s VEYRA_INTERNAL_LISTEN=:9090 VEYRA_INTERNAL_URL=%s veyra serve\n",
			n.ID, tok, n.InternalURL)
		return nil

	case "list":
		nodes, err := st.ListNodes(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tROLE\tSTATUS\tRTT(ms)\tINGRESS\tENABLED\tPROVIDERS\tINTERNAL_URL")
		for _, n := range nodes {
			role := "worker"
			if n.IsHub {
				role = "hub"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%v\t%v\t%d\t%s\n",
				n.ID, n.Name, role, n.Status, n.LastRTTMs, n.IngressEnabled, n.Enabled, n.ProviderCount, n.InternalURL)
		}
		return tw.Flush()

	case "rotate-token":
		id, err := parseTargetArg("node rotate-token", "id", args[1:])
		if err != nil {
			return fmt.Errorf("用法: veyra node rotate-token <id> 或 --id <id>")
		}
		tok, n, err := st.RotateNodeToken(ctx, id)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已轮换节点 %s (%s) 令牌（旧令牌立即失效，请更新副机环境变量）:\n%s\n", n.ID, n.Name, tok)
		return nil

	case "remove":
		id, err := parseTargetArg("node remove", "id", args[1:])
		if err != nil {
			return fmt.Errorf("用法: veyra node remove <id> 或 --id <id>")
		}
		if err := st.DeleteNode(ctx, id); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已删除节点 %s\n", id)
		return nil

	default:
		return fmt.Errorf("未知 node 子命令 %q", args[0])
	}
}
