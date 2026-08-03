package op

import (
	"io"
	"net/http"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/trajectory"
	"github.com/bestruirui/octopus/internal/utils/log"
)

var trajectoryWriter = trajectory.NewWriter()

// trajectoryConfig 从设置里读取当前配置。
// 每次调用都重新读一遍缓存里的设置，这样网页上改完立即生效，不需要重启。
func trajectoryConfig() trajectory.Config {
	enabled, err := SettingGetBool(model.SettingKeyTrajectoryDumpEnabled)
	if err != nil {
		return trajectory.Config{}
	}
	dir, err := SettingGetString(model.SettingKeyTrajectoryDumpDir)
	if err != nil {
		return trajectory.Config{}
	}
	maxSize, err := SettingGetInt(model.SettingKeyTrajectoryMaxSize)
	if err != nil {
		maxSize = 0
	}
	return trajectory.Config{
		Enabled:   enabled,
		Dir:       dir,
		MaxSizeMB: maxSize,
	}
}

// TrajectoryEnabled 返回轨迹采集是否已开启。
func TrajectoryEnabled() bool {
	return trajectoryConfig().Enabled
}

// TrajectoryDir 返回当前配置的轨迹目录。
func TrajectoryDir() string {
	return trajectoryConfig().Dir
}

// TrajectoryWrite 把一次完整往返写入轨迹文件。
//
// 轨迹采集是旁路功能，任何失败都只记日志，绝不影响转发结果。
func TrajectoryWrite(requestBody, responseBody []byte, headers http.Header, flowID string, duration time.Duration) {
	cfg := trajectoryConfig()
	if !cfg.Enabled {
		return
	}

	err := trajectoryWriter.Write(cfg, trajectory.Input{
		RequestBody:  requestBody,
		ResponseBody: responseBody,
		Headers:      headers,
		FlowID:       flowID,
		Duration:     duration,
	})
	if err == nil {
		return
	}
	if trajectory.IsQuotaExceeded(err) {
		// 触顶时只在状态翻转的那一次返回带说明的错误，这里如实告警一次。
		log.Warnf("trajectory dump stopped: %v", err)
		return
	}
	log.Warnf("failed to write trajectory: %v", err)
}

// TrajectoryArchiveTask 把不再活跃的会话文件打包成每日归档，并清理过期归档。
func TrajectoryArchiveTask() error {
	cfg := trajectoryConfig()
	if !cfg.Enabled {
		return nil
	}

	keepDays, err := SettingGetInt(model.SettingKeyTrajectoryKeepPeriod)
	if err != nil {
		return err
	}

	result, err := trajectory.ArchiveDaily(cfg.Dir, keepDays)
	if err != nil {
		return err
	}
	// 打包和清理都改变了目录占用，同步计数器避免配额判断偏离真实值。
	trajectoryWriter.NotifySizeChange(cfg.Dir)

	if len(result.Archives) > 0 || len(result.Pruned) > 0 {
		log.Infof("trajectory archive: %d sessions into %v, pruned %v",
			result.Sessions, result.Archives, result.Pruned)
	}
	return nil
}

// TrajectoryArchiveNow 立即执行一次打包，供网页手动触发。
func TrajectoryArchiveNow() (trajectory.ArchiveResult, error) {
	cfg := trajectoryConfig()

	keepDays, err := SettingGetInt(model.SettingKeyTrajectoryKeepPeriod)
	if err != nil {
		return trajectory.ArchiveResult{}, err
	}

	result, err := trajectory.ArchiveDaily(cfg.Dir, keepDays)
	if err != nil {
		return trajectory.ArchiveResult{}, err
	}
	trajectoryWriter.NotifySizeChange(cfg.Dir)
	return result, nil
}

// TrajectoryList 列出已生成的归档。
func TrajectoryList() ([]trajectory.ArchiveInfo, error) {
	return trajectory.ListArchives(trajectoryConfig().Dir)
}

// TrajectorySessions 统计当前尚未打包的会话文件。
func TrajectorySessions() (trajectory.SessionsInfo, error) {
	return trajectory.SessionsSummary(trajectoryConfig().Dir)
}

// TrajectoryStreamSessions 把当前会话文件即时打包写入 w，不删除原文件。
func TrajectoryStreamSessions(w io.Writer) (int, error) {
	return trajectory.StreamSessions(trajectoryConfig().Dir, w)
}

// TrajectoryResolve 校验归档名并返回可下载的绝对路径。
func TrajectoryResolve(name string) (string, error) {
	return trajectory.ResolveArchive(trajectoryConfig().Dir, name)
}

// TrajectoryClear 清空所有轨迹文件和归档。
func TrajectoryClear() error {
	cfg := trajectoryConfig()
	if err := trajectory.Clear(cfg.Dir); err != nil {
		return err
	}
	trajectoryWriter.NotifySizeChange(cfg.Dir)
	return nil
}
