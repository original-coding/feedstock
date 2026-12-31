// Package agentcli implements feedstock-connector-agent, the host-side agent
// CLI for feedstock data ingest and authorized downloads.
//
// The CLI is deliberately narrow:
//   - instance selection is only --work-root (a host data directory containing
//     connector.json and secrets/pat.txt); no pointer, install.env, default
//     install directory, environment override or credential flag is consulted;
//   - commands are guide, validate, ingest and download; operator commands
//     (serve/status/setup/ca/...) live in the separate feedstock-connector CLI;
//   - every agent-visible output is projected/desensitized so it never contains
//     the current instance's own credentials, certificates, config/secret paths
//     or removed flags.
package agentcli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/original-coding/feedstock/src/internal/agentguide"
)

const agentBinaryName = "feedstock-connector-agent"

type agent struct {
	stdin    io.Reader
	stdout   io.Writer
	stderr   io.Writer
	redactor *redactor
}

// Run is the unified entry point for feedstock-connector-agent.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	a := &agent{
		stdin:    stdin,
		stdout:   stdout,
		stderr:   stderr,
		redactor: newRedactor(),
	}
	return a.run(args)
}

// globalOptions carries flags accepted before the subcommand (for example
// `feedstock-connector-agent --work-root <data> download ...`).
type globalOptions struct {
	workRoot    string
	workRootSet bool
}

func (a *agent) fail(err error) int {
	return printFailure(a.stderr, err, a.redactor)
}

func (a *agent) printVersion() int {
	fmt.Fprintf(a.stdout, "%s %s\n", agentBinaryName, Version)
	return 0
}

func (a *agent) run(args []string) int {
	g := globalOptions{}
	cmd := ""
	var rest []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprint(a.stdout, totalHelp())
			return 0
		case arg == "--version":
			if len(args) != 1 {
				return a.fail(usageFailure("--version 不接受多余参数", helpHint("")))
			}
			return a.printVersion()
		case arg == "--work-root" || strings.HasPrefix(arg, "--work-root="):
			value, next, fail := takeValue(args, i, "work-root", "")
			if fail != nil {
				return a.fail(fail)
			}
			if g.workRootSet {
				return a.fail(usageFailure("重复参数：--work-root", helpHint("")))
			}
			if fail := checkWorkRootArgument(value); fail != nil {
				return a.fail(fail)
			}
			g.workRoot = value
			g.workRootSet = true
			i = next
		case strings.HasPrefix(arg, "-"):
			// Never echo the rejected argument: removed flags must not appear in
			// agent-visible errors.
			return a.fail(unknownParamFailure(""))
		default:
			cmd = arg
			rest = args[i+1:]
			i = len(args)
		}
	}
	if cmd == "" {
		fmt.Fprint(a.stdout, totalHelp())
		return 0
	}
	switch cmd {
	case "help":
		return a.handleHelp(rest)
	case "guide":
		return a.runGuide(g, rest)
	case "validate":
		return a.runValidate(g, rest)
	case "ingest":
		return a.runIngest(g, rest)
	case "download":
		return a.runDownload(g, rest)
	default:
		return a.fail(usageFailure("未知命令", helpHint("")))
	}
}

func (a *agent) handleHelp(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(a.stdout, totalHelp())
		return 0
	}
	if len(args) > 1 {
		return a.fail(usageFailure("help 参数过多", helpHint("help")))
	}
	topic := args[0]
	switch topic {
	case "--help", "-h", "help":
		fmt.Fprint(a.stdout, helpHelp())
		return 0
	}
	if text, ok := commandHelp(topic); ok {
		fmt.Fprint(a.stdout, text)
		return 0
	}
	return a.fail(usageFailure("未知命令", helpHint("")))
}

// takeValue parses a `--flag value` or `--flag=value` option value. It never
// echoes values or option names in errors beyond the requested flag itself.
func takeValue(args []string, index int, flag, cmd string) (string, int, *Failure) {
	arg := args[index]
	if eq := strings.Index(arg, "="); eq >= 0 {
		value := arg[eq+1:]
		if value == "" {
			return "", index, usageFailure("--"+flag+" 需要一个非空值", helpHint(cmd))
		}
		return value, index, nil
	}
	if index+1 >= len(args) || args[index+1] == "" || strings.HasPrefix(args[index+1], "--") {
		return "", index, usageFailure("--"+flag+" 需要一个值", helpHint(cmd))
	}
	return args[index+1], index + 1, nil
}

// checkWorkRootArgument rejects malformed (empty/control-character) work-root
// values for every command. Directory existence and readability are checked
// only when the work root is actually loaded (ingest/download; validate reads
// its config when supplied; guide accepts --work-root as a no-op).
func checkWorkRootArgument(value string) *Failure {
	if value == "" || strings.ContainsRune(value, 0) || stringHasControl(value) {
		return usageFailure("工作根路径无效（不能为空或包含控制字符）", "请传入正常的工作根目录路径后重试。")
	}
	return nil
}

func helpHint(cmd string) string {
	if cmd == "" {
		return "运行 feedstock-connector-agent --help 查看用法。"
	}
	return "运行 feedstock-connector-agent " + cmd + " --help 查看用法。"
}

func unknownParamFailure(cmd string) *Failure {
	return usageFailure("未知参数", helpHint(cmd))
}

func positionalFailure(cmd string) *Failure {
	return usageFailure("不接受位置参数", helpHint(cmd))
}

func (a *agent) runGuide(g globalOptions, args []string) int {
	workRootSet := g.workRootSet
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprint(a.stdout, guideHelp())
			return 0
		case arg == "--version":
			return a.printVersion()
		case arg == "--work-root" || strings.HasPrefix(arg, "--work-root="):
			value, next, fail := takeValue(args, i, "work-root", "guide")
			if fail != nil {
				return a.fail(fail)
			}
			if fail := checkWorkRootArgument(value); fail != nil {
				return a.fail(fail)
			}
			if workRootSet {
				return a.fail(usageFailure("重复参数：--work-root", helpHint("guide")))
			}
			workRootSet = true
			i = next
		case arg == "--":
			return a.fail(positionalFailure("guide"))
		case strings.HasPrefix(arg, "-"):
			return a.fail(unknownParamFailure("guide"))
		default:
			return a.fail(positionalFailure("guide"))
		}
	}
	// guide is the single static agent guide; --work-root is accepted for a
	// uniform command surface but never required or read.
	fmt.Fprint(a.stdout, agentguide.Text())
	return 0
}

func (a *agent) runValidate(g globalOptions, args []string) int {
	workRoot, workRootSet := g.workRoot, g.workRootSet
	request := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprint(a.stdout, validateHelp())
			return 0
		case arg == "--version":
			return a.printVersion()
		case arg == "--work-root" || strings.HasPrefix(arg, "--work-root="):
			value, next, fail := takeValue(args, i, "work-root", "validate")
			if fail != nil {
				return a.fail(fail)
			}
			if fail := checkWorkRootArgument(value); fail != nil {
				return a.fail(fail)
			}
			if workRootSet {
				return a.fail(usageFailure("重复参数：--work-root", helpHint("validate")))
			}
			workRoot = value
			workRootSet = true
			i = next
		case arg == "--request" || strings.HasPrefix(arg, "--request="):
			value, next, fail := takeValue(args, i, "request", "validate")
			if fail != nil {
				return a.fail(fail)
			}
			request = value
			i = next
		case arg == "--":
			return a.fail(positionalFailure("validate"))
		case strings.HasPrefix(arg, "-"):
			return a.fail(unknownParamFailure("validate"))
		default:
			return a.fail(positionalFailure("validate"))
		}
	}
	if request == "" {
		return a.fail(usageFailure("validate 需要 --request <文件|->", helpHint("validate")))
	}
	raw, fail := readRequestSource(request, a.stdin)
	if fail != nil {
		return a.fail(fail)
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	// --work-root is optional for validate. When supplied, only the instance
	// configuration is read (no credentials, no network) to recognize a
	// container /data path view so hash checks can map to the work root; an
	// invalid supplied work root is an instance error (exit 2).
	dataRoot := ""
	if workRootSet {
		cfg, fail := loadWorkRootConfig(workRoot)
		if fail != nil {
			return a.fail(fail)
		}
		if cfg.Container {
			dataRoot = cfg.Dir
		}
		a.redactor.addWorkRootPaths(cfg.Dir)
	}
	result, fail := runPreflight(raw, cwd, dataRoot, workRootSet)
	if fail != nil {
		return a.fail(fail)
	}
	a.printPreflightNotes(a.stdout, result.Notes)
	if len(result.Errors) > 0 {
		return a.printPreflightErrors(a.stderr, result.Errors)
	}
	fmt.Fprint(a.stdout, preflightOKOutput(result))
	return 0
}

func totalHelp() string {
	return `feedstock-connector-agent — feedstock 连接器 agent CLI

用法:
  feedstock-connector-agent guide    [--work-root <目录>]
  feedstock-connector-agent validate --request <文件|-> [--work-root <目录>]
  feedstock-connector-agent ingest   --work-root <目录> --request <文件|->
  feedstock-connector-agent download --work-root <目录> --project-id <uuid> --file-id <uuid> --out <路径> [--force] [--json]
  feedstock-connector-agent --help | -h
  feedstock-connector-agent --version

命令:
  guide     输出 feedstock 数据接入指南（与 MCP 工具 feedstock_get_ingest_guide 返回同一份文本）；不要求 --work-root
  validate  只读、离线预检接入请求；通过退出 0，校验失败退出 1，用法/读取/JSON 错误退出 2
  ingest    预检通过后把接入请求提交给当前实例；必须 --work-root；成功时 stdout 输出接入结果 JSON
  download  下载已授权文件到本机指定路径；必须 --work-root；不执行预检

选项:
  --work-root <目录>   连接器实例的宿主机数据目录（由 MCP 工具 feedstock_get_ingest_work_root 或运维提供）；
                       ingest/download 必须提供，guide/validate 可选；同时支持 --work-root=<目录>
  --request <文件|->   ingest-request JSON 文件；- 表示从标准输入读取
  --project-id <uuid>  项目 ID（download 必填）
  --file-id <uuid>     文件 ID（download 必填）
  --out <路径>         目标文件路径（download 必填）
  --force              覆盖已存在的目标文件（仅替换目标本身，不写穿符号链接）
  --json               以 JSON 输出下载结果（stdout 仅 JSON）
  --help, -h           显示帮助
  --version            显示版本

说明:
  - 实例只由 --work-root 选择；不读取当前实例指针、默认安装目录或环境变量中的实例选择。
  - 实例运行所需的凭据与证书由 CLI 自行从工作根读取，不需要也不能通过命令行传入，不会出现在输出中。
  - 工作根不可用或当前实例认证失败时返回通用的“当前实例不可用”错误，请交由运维/数据所有者处理。
  - validate 不联网；ingest 提交前自动运行同一套预检，有错误直接拒绝、不提交。
  - 只读/写入范围：validate 只读请求与本地源文件；ingest 仅提交请求，容器形态下使用工作根内的接入临时目录；download 只写 --out。
  - 不包含连接器运维命令；连接器启停、状态与配置由运维使用主 CLI。
`
}

func helpHelp() string {
	return `用法: feedstock-connector-agent help [命令]

显示总帮助或指定命令的帮助。

示例:
  feedstock-connector-agent help
  feedstock-connector-agent help guide
  feedstock-connector-agent --help
`
}

func commandHelp(cmd string) (string, bool) {
	switch cmd {
	case "guide":
		return guideHelp(), true
	case "validate":
		return validateHelp(), true
	case "ingest":
		return ingestHelp(), true
	case "download":
		return downloadHelp(), true
	}
	return "", false
}

func guideHelp() string {
	return `用法: feedstock-connector-agent guide [--work-root <目录>]

输出 feedstock 数据接入指南（Markdown 文本），与 MCP 工具 feedstock_get_ingest_guide 返回同一份文本。
guide 不要求 --work-root；提供时仅用于与其他命令保持一致的调用形式，不读取或修改实例。

选项:
  --work-root <目录>   可选；仅用于与其他命令保持一致的调用形式
  --help, -h           显示本帮助
  --version            显示版本

示例:
  feedstock-connector-agent guide
  feedstock-connector-agent --work-root <work_root> guide
`
}

func validateHelp() string {
	return `用法: feedstock-connector-agent validate --request <文件|-> [--work-root <目录>]

只读、离线预检 ingest-request：字段/长度/路径/标签/密级约束、files 非空、content_hash 格式及与本地
源文件的 SHA-256 一致性、请求文本中的疑似业务凭据/敏感信息；不扫描源文件全文，不调用连接器或中心，
不读取凭据。相对 local_disk_path 按当前工作目录解析；不要求 --work-root。
提供 --work-root 时仅读取工作根配置以识别容器路径视图：容器形态下把 /data 或 /data/... 形式的
local_disk_path 映射到工作根后核对 content_hash；未提供工作根时容器视图路径只给非阻断提示、不做猜测；
独立包实例不对 /data 路径做映射。
通过退出 0；校验失败退出 1；用法/读取/JSON 错误退出 2。提示（[INFO]）不阻断，错误（[FAIL]）阻断。

选项:
  --request <文件|->   接入请求 JSON（必填）；- 表示从标准输入读取
  --work-root <目录>   可选；提供时读取工作根配置（不读凭据、不联网）以解析容器 /data 路径并核对 hash
  --help, -h           显示本帮助
  --version            显示版本

示例:
  feedstock-connector-agent validate --request ./ingest-request.json
  feedstock-connector-agent --work-root <work_root> validate --request ./ingest-request.json
  cat ./ingest-request.json | feedstock-connector-agent validate --request -
`
}

func ingestHelp() string {
	return `用法: feedstock-connector-agent ingest --work-root <目录> --request <文件|->

把接入请求提交给 --work-root 指定的连接器实例。提交前自动运行与 validate 相同的离线预检；
预检有错误（或请求读取/JSON 无效）时直接拒绝，不提交、不创建接入临时目录、不触达连接器。
预检通过后，容器形态实例会把宿主可读源文件复制到工作根内的接入临时目录并把请求中的路径改写为容器视图，
提交完成后清理；独立包/Windows 实例直接使用宿主路径。成功时 stdout 输出接入结果 JSON。

选项:
  --work-root <目录>   当前连接器实例的宿主机数据目录（必填）
  --request <文件|->   接入请求 JSON（必填）；- 表示从标准输入读取
  --help, -h           显示本帮助
  --version            显示版本

示例:
  feedstock-connector-agent --work-root <work_root> ingest --request ./ingest-request.json
  cat ./ingest-request.json | feedstock-connector-agent ingest --work-root <work_root> --request -

退出码:
  0 成功；1 预检/业务/API/网络失败；2 用法/输入/实例/配置错误
`
}
