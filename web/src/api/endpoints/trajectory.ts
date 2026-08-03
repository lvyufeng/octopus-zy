import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { apiClient, API_BASE_URL } from '../client';
import { logger } from '@/lib/logger';
import { useAuthStore } from './user';

/**
 * 某一天的轨迹数据
 *
 * archived 为 true 表示已被归档任务打成 tar.gz；false 表示仍是散文件
 * （今天的数据，或归档任务还没轮到的隔日数据）。两种都能直接下载。
 */
export interface TrajectoryDay {
    date: string;       // 形如 2026-08-03
    sessions: number;   // 该天的会话文件数
    size: number;       // 字节
    archived: boolean;  // 是否已打包
    mod_time: number;   // Unix 秒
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
 * 按天列出轨迹 Hook
 */
export function useTrajectoryDays(enabled = true) {
    return useQuery({
        queryKey: ['trajectory', 'days'],
        queryFn: async () => {
            return apiClient.get<TrajectoryDay[]>('/api/v1/trajectory/days');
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
 * 下载某一天的轨迹（浏览器另存为）
 *
 * 下载接口返回二进制流而不是 JSON，走不了 apiClient，
 * 因此这里手动拼 Authorization 头再用 blob 存盘。
 */
export function useDownloadTrajectoryDay() {
    return useMutation({
        mutationFn: async (date: string) => {
            const token = useAuthStore.getState().token;
            if (!token) throw new Error('Not authenticated');

            const url = `${API_BASE_URL}/api/v1/trajectory/download?date=${encodeURIComponent(date)}`;
            const res = await fetch(url, {
                method: 'GET',
                headers: { Authorization: `Bearer ${token}` },
            });
            if (!res.ok) {
                const text = await res.text();
                throw new Error(text || res.statusText);
            }

            const blob = await res.blob();
            const objectUrl = URL.createObjectURL(blob);
            try {
                const a = document.createElement('a');
                a.href = objectUrl;
                a.download = `${date}.tar.gz`;
                document.body.appendChild(a);
                a.click();
                a.remove();
            } finally {
                URL.revokeObjectURL(objectUrl);
            }
            return { date };
        },
        onError: (error) => {
            logger.error('轨迹下载失败:', error);
        },
    });
}
