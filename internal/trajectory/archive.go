package trajectory

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// errQuotaExceeded 表示目录已达容量上限、本条记录未写入。
var errQuotaExceeded = errors.New("trajectory quota exceeded")

// IsQuotaExceeded 判断错误是否为容量上限导致的跳过。
func IsQuotaExceeded(err error) bool {
	return errors.Is(err, errQuotaExceeded)
}

const (
	archiveExt  = ".tar.gz"
	dateLayout  = "2006-01-02"
	sessionGlob = "session_*.jsonl"
)

// ArchiveInfo 描述一个归档文件，用于 API 列表展示。
type ArchiveInfo struct {
	Name    string `json:"name"`     // 形如 2026-08-03.tar.gz
	Date    string `json:"date"`     // 形如 2026-08-03
	Size    int64  `json:"size"`     // 字节
	ModTime int64  `json:"mod_time"` // Unix 秒
}

// ArchiveResult 汇总一次打包操作的结果。
type ArchiveResult struct {
	Archives []string `json:"archives"` // 本次生成/更新的归档文件名
	Sessions int      `json:"sessions"` // 打包的会话文件数
	Pruned   []string `json:"pruned"`   // 因过期被删除的归档文件名
}

// ArchiveDaily 把不再活跃的会话文件按日期打包，并清理过期归档。
//
// 判定标准是文件的修改时间：修改日期早于今天的才会被打包，
// 今天仍在写入的会话保持原样。跨午夜的会话归到它最后活跃的那一天。
func ArchiveDaily(dir string, keepDays int) (ArchiveResult, error) {
	var result ArchiveResult

	dir = strings.TrimSpace(dir)
	if dir == "" {
		return result, fmt.Errorf("trajectory dir is empty")
	}

	sessionsDir := SessionsDir(dir)
	archivesDir := ArchivesDir(dir)
	if err := os.MkdirAll(archivesDir, 0o755); err != nil {
		return result, err
	}

	matches, err := filepath.Glob(filepath.Join(sessionsDir, sessionGlob))
	if err != nil {
		return result, err
	}

	// 按日期分组，同一天的会话文件进同一个包。
	today := time.Now().Format(dateLayout)
	byDate := make(map[string][]string)
	for _, path := range matches {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		date := info.ModTime().Format(dateLayout)
		if date >= today {
			// 今天（或时钟回拨导致的未来时间）仍可能被追加，留到下一次打包。
			continue
		}
		byDate[date] = append(byDate[date], path)
	}

	dates := make([]string, 0, len(byDate))
	for date := range byDate {
		dates = append(dates, date)
	}
	sort.Strings(dates)

	for _, date := range dates {
		files := byDate[date]
		sort.Strings(files)
		archived, err := archiveDate(archivesDir, date, files)
		if err != nil {
			return result, err
		}
		result.Archives = append(result.Archives, date+archiveExt)
		result.Sessions += archived
	}

	pruned, err := pruneExpiredArchives(archivesDir, keepDays)
	if err != nil {
		return result, err
	}
	result.Pruned = pruned

	return result, nil
}

// archiveDate 把一组会话文件打进 <date>.tar.gz，成功后删除原文件。
//
// 先写临时文件再 rename，避免打包中途失败留下半个损坏的归档。
// 同一天已存在归档时（比如手动触发过一次），把已有内容一并搬进新包，不丢数据。
func archiveDate(archivesDir, date string, files []string) (int, error) {
	target := filepath.Join(archivesDir, date+archiveExt)

	tmp, err := os.CreateTemp(archivesDir, "."+date+".*.tmp")
	if err != nil {
		return 0, err
	}
	tmpPath := tmp.Name()
	// 出错路径上清掉临时文件；成功 rename 后这次 Remove 会失败，忽略即可。
	defer func() {
		tmp.Close()
		os.Remove(tmpPath)
	}()

	gzWriter := gzip.NewWriter(tmp)
	tarWriter := tar.NewWriter(gzWriter)

	var count int

	// 已有归档的内容先搬过来，保证重复打包同一天不会覆盖丢数据。
	existing, err := copyExistingArchive(tarWriter, target)
	if err != nil {
		return 0, err
	}
	count += existing

	for _, path := range files {
		if err := appendFileToTar(tarWriter, path); err != nil {
			return 0, err
		}
		count++
	}

	if err := tarWriter.Close(); err != nil {
		return 0, err
	}
	if err := gzWriter.Close(); err != nil {
		return 0, err
	}
	if err := tmp.Sync(); err != nil {
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return 0, err
	}

	// 归档已经落盘，现在才删原始会话文件。
	for _, path := range files {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return count, err
		}
	}
	return count, nil
}

// copyExistingArchive 把已存在的归档内容转写进新的 tar，返回搬运的条目数。
func copyExistingArchive(dst *tar.Writer, path string) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	defer file.Close()

	gzReader, err := gzip.NewReader(file)
	if err != nil {
		// 已有归档损坏时不阻塞本次打包，当作没有历史内容处理。
		return 0, nil
	}
	defer gzReader.Close()

	tarReader := tar.NewReader(gzReader)
	var count int
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return count, nil
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		if err := dst.WriteHeader(header); err != nil {
			return count, err
		}
		if _, err := io.Copy(dst, tarReader); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

// appendFileToTar 把单个会话文件写进 tar。
func appendFileToTar(dst *tar.Writer, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return err
	}

	size := info.Size()
	header := &tar.Header{
		Name:    filepath.Base(path),
		Mode:    0o644,
		Size:    size,
		ModTime: info.ModTime(),
		Format:  tar.FormatPAX,
	}
	if err := dst.WriteHeader(header); err != nil {
		return err
	}

	// 必须严格按头里声明的 size 写：打包当天仍在追加的会话时文件会变长，
	// 用无上限的 io.Copy 会多写出字节，导致整个 tar 结构错位。
	// 会话文件只追加不截断，所以按快照长度读到的一定是完整的若干行。
	written, err := io.Copy(dst, io.LimitReader(file, size))
	if err != nil {
		return err
	}
	if written < size {
		// 理论上不会发生（只追加），但 tar 头已声明长度，必须补齐否则包结构损坏。
		if _, err := dst.Write(make([]byte, size-written)); err != nil {
			return err
		}
	}
	return nil
}

// ListArchives 列出归档文件，按日期倒序（最新在前）。
func ListArchives(dir string) ([]ArchiveInfo, error) {
	entries, err := os.ReadDir(ArchivesDir(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return []ArchiveInfo{}, nil
		}
		return nil, err
	}

	archives := make([]ArchiveInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), archiveExt) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		archives = append(archives, ArchiveInfo{
			Name:    entry.Name(),
			Date:    strings.TrimSuffix(entry.Name(), archiveExt),
			Size:    info.Size(),
			ModTime: info.ModTime().Unix(),
		})
	}

	sort.Slice(archives, func(i, j int) bool {
		return archives[i].Name > archives[j].Name
	})
	return archives, nil
}

// SessionsInfo 描述当前仍在写入的会话文件，用于网页展示可下载的实时数据量。
type SessionsInfo struct {
	Count int   `json:"count"` // 会话文件数
	Size  int64 `json:"size"`  // 合计字节
}

// SessionsSummary 统计尚未打包的会话文件。
func SessionsSummary(dir string) (SessionsInfo, error) {
	var info SessionsInfo

	dir = strings.TrimSpace(dir)
	if dir == "" {
		return info, fmt.Errorf("trajectory dir is empty")
	}

	matches, err := filepath.Glob(filepath.Join(SessionsDir(dir), sessionGlob))
	if err != nil {
		return info, err
	}
	for _, path := range matches {
		stat, err := os.Stat(path)
		if err != nil {
			continue
		}
		info.Count++
		info.Size += stat.Size()
	}
	return info, nil
}

// StreamSessions 把当前所有会话文件打成 tar.gz 写入 w，返回打包的文件数。
//
// 与 ArchiveDaily 不同，这里是只读的：不跳过今天的文件，也不删除原文件。
// 当天的会话还在追加，用户想立刻取走数据时用这个接口，不影响后续正常归档。
func StreamSessions(dir string, w io.Writer) (int, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return 0, fmt.Errorf("trajectory dir is empty")
	}

	matches, err := filepath.Glob(filepath.Join(SessionsDir(dir), sessionGlob))
	if err != nil {
		return 0, err
	}
	sort.Strings(matches)

	gzWriter := gzip.NewWriter(w)
	tarWriter := tar.NewWriter(gzWriter)

	var count int
	for _, path := range matches {
		// 边写边被追加是正常情况：tar 头里的 Size 取快照时的大小，
		// appendFileToTar 用 io.Copy 按该长度截断，读到的仍是完整的若干行。
		if err := appendFileToTar(tarWriter, path); err != nil {
			if os.IsNotExist(err) {
				// 打包过程中被归档任务移走，跳过即可。
				continue
			}
			return count, err
		}
		count++
	}

	if err := tarWriter.Close(); err != nil {
		return count, err
	}
	return count, gzWriter.Close()
}

// ResolveArchive 校验归档名并返回其绝对路径。
//
// 只接受归档目录里真实存在的条目名，因此下载接口无法被构造成任意路径读取。
func ResolveArchive(dir, name string) (string, error) {
	archives, err := ListArchives(dir)
	if err != nil {
		return "", err
	}
	for _, archive := range archives {
		if archive.Name == name {
			return filepath.Join(ArchivesDir(dir), archive.Name), nil
		}
	}
	return "", fmt.Errorf("archive not found: %s", name)
}

// pruneExpiredArchives 删除超过保留天数的归档，返回被删除的文件名。
func pruneExpiredArchives(archivesDir string, keepDays int) ([]string, error) {
	if keepDays <= 0 {
		return nil, nil
	}

	cutoff := time.Now().AddDate(0, 0, -keepDays).Format(dateLayout)

	entries, err := os.ReadDir(archivesDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var pruned []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), archiveExt) {
			continue
		}
		// 归档名就是日期，字典序比较等价于时间比较。
		if strings.TrimSuffix(entry.Name(), archiveExt) >= cutoff {
			continue
		}
		if err := os.Remove(filepath.Join(archivesDir, entry.Name())); err != nil && !os.IsNotExist(err) {
			return pruned, err
		}
		pruned = append(pruned, entry.Name())
	}
	return pruned, nil
}

// pruneOldestArchives 从最旧的归档开始删，直到腾出 needed 字节，返回实际释放量。
func pruneOldestArchives(archivesDir string, needed int64) (int64, error) {
	if needed <= 0 {
		return 0, nil
	}

	entries, err := os.ReadDir(archivesDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}

	type candidate struct {
		name string
		size int64
	}
	candidates := make([]candidate, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), archiveExt) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		candidates = append(candidates, candidate{name: entry.Name(), size: info.Size()})
	}

	// 名字是日期，升序即最旧优先。
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].name < candidates[j].name
	})

	var freed int64
	for _, c := range candidates {
		if freed >= needed {
			break
		}
		if err := os.Remove(filepath.Join(archivesDir, c.name)); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return freed, err
		}
		freed += c.size
	}
	return freed, nil
}

// Clear 删除目录下所有会话文件和归档。
func Clear(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return fmt.Errorf("trajectory dir is empty")
	}
	for _, sub := range []string{SessionsDir(dir), ArchivesDir(dir)} {
		if err := os.RemoveAll(sub); err != nil {
			return err
		}
		if err := os.MkdirAll(sub, 0o755); err != nil {
			return err
		}
	}
	return nil
}
