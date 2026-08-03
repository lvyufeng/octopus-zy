import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { apiClient, API_BASE_URL } from '../client';
import { logger } from '@/lib/logger';
import { useAuthStore } from './user';

/**
 * 轨迹归档文件
 */
export interface TrajectoryArchive {
    name: string;      // 形如 2026-08-03.tar.gz
    date: string;      // 形如 2026-08-03
    size: number;      // 字节
    mod_time: number;  // Unix 秒
}

/**
 * 尚未打包的实时会话统计
 */
export interface TrajectorySessions {
    count: number;  // 会话文件数
    size: number;   // 合计字节
}

/**
 * 打包操作结果
 */
export interface TrajectoryArchiveResult {
    archives: string[] | null;  // 本次生成/更新的归档
    sessions: number;           // 打包的会话文件数
    pruned: string[] | null;    // 因过期被删除的归档
}

/**
 * 获取归档列表 Hook
 */
export function useTrajectoryList(enabled: boolean) {
    return useQuery({
        queryKey: ['trajectory', 'list'],
        queryFn: async () => {
            return apiClient.get<TrajectoryArchive[]>('/api/v1/trajectory/list');
        },
        // 关闭轨迹采集时不必轮询。
        enabled,
        refetchInterval: 60000,
    });
}

/**
 * 获取当前实时会话统计 Hook
 */
export function useTrajectorySessions(enabled: boolean) {
    return useQuery({
        queryKey: ['trajectory', 'sessions'],
        queryFn: async () => {
            return apiClient.get<TrajectorySessions>('/api/v1/trajectory/sessions');
        },
        enabled,
        refetchInterval: 60000,
    });
}

/**
 * 立即打包 Hook
 */
export function useArchiveTrajectory() {
    const queryClient = useQueryClient();

    return useMutation({
        mutationFn: async () => {
            return apiClient.post<TrajectoryArchiveResult>('/api/v1/trajectory/archive', {});
        },
        onSuccess: () => {
            queryClient.invalidateQueries({ queryKey: ['trajectory'] });
        },
        onError: (error) => {
            logger.error('轨迹打包失败:', error);
        },
    });
}

/**
 * 清空轨迹 Hook
 */
export function useClearTrajectory() {
    const queryClient = useQueryClient();

    return useMutation({
        mutationFn: async () => {
            return apiClient.delete<null>('/api/v1/trajectory/clear');
        },
        onSuccess: () => {
            queryClient.invalidateQueries({ queryKey: ['trajectory'] });
        },
        onError: (error) => {
            logger.error('轨迹清空失败:', error);
        },
    });
}

/**
 * 带鉴权头取回文件并触发浏览器另存为。
 *
 * 下载接口返回的是二进制流而不是 JSON，走不了 apiClient，
 * 因此这里手动拼 Authorization 头再用 blob 存盘。
 */
async function saveAsFile(path: string, fallbackName: string) {
    const token = useAuthStore.getState().token;
    if (!token) throw new Error('Not authenticated');

    const res = await fetch(`${API_BASE_URL}${path}`, {
        method: 'GET',
        headers: { Authorization: `Bearer ${token}` },
    });
    if (!res.ok) {
        const text = await res.text();
        throw new Error(text || res.statusText);
    }

    // 服务端给出的文件名优先（当前会话包名带时间戳，由服务端生成）。
    let name = fallbackName;
    const disposition = res.headers.get('Content-Disposition');
    const matched = disposition?.match(/filename="?([^"]+)"?/);
    if (matched?.[1]) name = matched[1];

    const blob = await res.blob();
    const objectUrl = URL.createObjectURL(blob);
    try {
        const a = document.createElement('a');
        a.href = objectUrl;
        a.download = name;
        document.body.appendChild(a);
        a.click();
        a.remove();
    } finally {
        URL.revokeObjectURL(objectUrl);
    }
    return { name };
}

/**
 * 下载归档（浏览器另存为）
 */
export function useDownloadTrajectory() {
    return useMutation({
        mutationFn: async (name: string) => {
            return saveAsFile(
                `/api/v1/trajectory/download?name=${encodeURIComponent(name)}`,
                name
            );
        },
        onError: (error) => {
            logger.error('轨迹下载失败:', error);
        },
    });
}

/**
 * 下载当前仍在写入的会话（不等隔日打包，也不删除原文件）
 */
export function useDownloadCurrentTrajectory() {
    return useMutation({
        mutationFn: async () => {
            return saveAsFile('/api/v1/trajectory/download-current', 'trajectories-current.tar.gz');
        },
        onError: (error) => {
            logger.error('当前轨迹下载失败:', error);
        },
    });
}
