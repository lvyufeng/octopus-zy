package trajectory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	sessionsDirName = "sessions"
	archivesDirName = "archives"

	// sessionIDMaxLen 限制文件名长度，避免异常请求头撑爆路径上限。
	sessionIDMaxLen = 128
)

// Config 是写入器运行所需的配置，由调用方从 settings 读取后传入。
// 每次写入都重新取一份，这样网页上改设置可以立即生效，不需要重启。
type Config struct {
	Enabled   bool
	Dir       string
	MaxSizeMB int
}

// Writer 负责把记录追加到会话文件，并守住目录总容量上限。
//
// 写入策略：每次 open-append-close，不维护常驻文件句柄。
// 一次 API 往返才写一行，间隔在秒级，这点开销可以忽略；
// 换来的是没有 fd 泄漏、进程退出时也不需要额外的 flush 逻辑。
type Writer struct {
	mu sync.Mutex

	// dir 是当前已完成初始化的目录；配置改到新目录时需要重新统计容量。
	dir string
	// size 是 dir 下所有轨迹文件的总字节数，避免每次写入都遍历目录。
	size int64
	// quotaExceeded 记录是否已经因为超限停写，用于只告警一次而不是每条记录都刷日志。
	quotaExceeded bool
}

// NewWriter 创建一个写入器。目录会在首次写入时惰性初始化。
func NewWriter() *Writer {
	return &Writer{}
}

// sanitizeSessionID 把会话 ID 收敛成安全的文件名片段。
// 只保留字母、数字、连字符和下划线，因此 "../" 一类的路径穿越尝试
// 会被剥离成无害字符，不可能逃出 sessions 目录。
func sanitizeSessionID(id string) string {
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '-', r == '_':
			b.WriteRune(r)
		}
		if b.Len() >= sessionIDMaxLen {
			break
		}
	}
	return b.String()
}

// SessionsDir 返回存放实时会话文件的目录。
func SessionsDir(dir string) string {
	return filepath.Join(dir, sessionsDirName)
}

// ArchivesDir 返回存放每日打包产物的目录。
func ArchivesDir(dir string) string {
	return filepath.Join(dir, archivesDirName)
}

// Write 把一次往返追加到对应的会话文件。
//
// 返回 nil 表示这条记录被正常处理（写入，或按配置/条件跳过）。
// 调用方不应该因为这里的错误影响转发本身 —— 轨迹采集是旁路功能。
func (w *Writer) Write(cfg Config, in Input) error {
	if !cfg.Enabled {
		return nil
	}

	sessionID := sanitizeSessionID(in.SessionID())
	if sessionID == "" {
		// 没有会话头（或头部内容全是非法字符）的请求不属于 Claude Code 轨迹，跳过。
		return nil
	}
	if len(in.RequestBody) == 0 || len(in.ResponseBody) == 0 {
		// 失败的轮次没有可用响应，DB 日志里已有记录，轨迹文件只收完整往返。
		return nil
	}

	rec, err := newRecord(in)
	if err != nil {
		return err
	}
	line, err := marshalLine(rec)
	if err != nil {
		return err
	}

	dir := strings.TrimSpace(cfg.Dir)
	if dir == "" {
		return fmt.Errorf("trajectory dir is empty")
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.ensureDirLocked(dir); err != nil {
		return err
	}

	// 容量检查放在写入前：超限时先尝试删掉最旧的归档腾出空间，
	// 腾不出来就停止写入并告警，不能让轨迹采集把磁盘写满拖垮 relay。
	if err := w.enforceQuotaLocked(cfg, int64(len(line))); err != nil {
		return err
	}

	path := filepath.Join(SessionsDir(dir), "session_"+sessionID+".jsonl")
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	written, writeErr := file.Write(line)
	closeErr := file.Close()

	// 即使写入报错也要把已落盘的字节计入总量，否则计数器会逐渐低于真实占用。
	w.size += int64(written)

	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// ensureDirLocked 建目录，并在目录变化时重新统计已有占用。
func (w *Writer) ensureDirLocked(dir string) error {
	if w.dir == dir {
		return nil
	}
	if err := os.MkdirAll(SessionsDir(dir), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(ArchivesDir(dir), 0o755); err != nil {
		return err
	}

	size, err := dirSize(dir)
	if err != nil {
		return err
	}
	w.dir = dir
	w.size = size
	w.quotaExceeded = false
	return nil
}

// enforceQuotaLocked 在写入 incoming 字节前确保不超过配置上限。
func (w *Writer) enforceQuotaLocked(cfg Config, incoming int64) error {
	if cfg.MaxSizeMB <= 0 {
		// 未配置上限时不做限制，但仍然维护计数器。
		w.quotaExceeded = false
		return nil
	}

	limit := int64(cfg.MaxSizeMB) * 1024 * 1024
	if w.size+incoming <= limit {
		w.quotaExceeded = false
		return nil
	}

	// 先删归档：归档是已经打包完成的历史数据，比正在写入的当天会话更适合淘汰。
	freed, err := pruneOldestArchives(ArchivesDir(w.dir), w.size+incoming-limit)
	if err != nil {
		return err
	}
	w.size -= freed

	if w.size+incoming > limit {
		if w.quotaExceeded {
			// 已经告警过，静默跳过，避免每条记录刷一行日志。
			return errQuotaExceeded
		}
		w.quotaExceeded = true
		return fmt.Errorf("%w: %d MB limit reached, stopped writing trajectories", errQuotaExceeded, cfg.MaxSizeMB)
	}

	w.quotaExceeded = false
	return nil
}

// NotifySizeChange 在外部改动了目录内容（打包、清理）后同步计数器。
func (w *Writer) NotifySizeChange(dir string) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.dir != dir {
		return
	}
	if size, err := dirSize(dir); err == nil {
		w.size = size
	}
}

// dirSize 统计目录下所有普通文件的总字节数。
func dirSize(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			// 目录不存在时按 0 处理；单个文件读不到就跳过，不要因此让整次写入失败。
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		total += info.Size()
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	return total, nil
}
