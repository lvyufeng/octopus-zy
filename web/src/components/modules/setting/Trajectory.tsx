import { useEffect, useRef, useState } from 'react';
import { useTranslations } from 'use-intl';
import { Route, FolderOpen, Calendar, HardDrive, Package, Download, Trash2 } from 'lucide-react';
import { Input } from '@/components/ui/input';
import { Switch } from '@/components/ui/switch';
import { Button } from '@/components/ui/button';
import { useSettingList, useSetSetting, SettingKey } from '@/api/endpoints/setting';
import {
    useTrajectoryList,
    useTrajectorySessions,
    useArchiveTrajectory,
    useClearTrajectory,
    useDownloadTrajectory,
    useDownloadCurrentTrajectory,
} from '@/api/endpoints/trajectory';
import { toast } from '@/components/common/Toast';

function formatSize(bytes: number) {
    if (bytes < 1024) return `${bytes} B`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    if (bytes < 1024 * 1024 * 1024) return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
    return `${(bytes / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

export function SettingTrajectory() {
    const t = useTranslations('setting');
    const { data: settings } = useSettingList();
    const setSetting = useSetSetting();

    const [enabled, setEnabled] = useState(false);
    const [dir, setDir] = useState('data/trajectories');
    const [keepPeriod, setKeepPeriod] = useState('30');
    const [maxSize, setMaxSize] = useState('2048');

    const initialDir = useRef('data/trajectories');
    const initialKeepPeriod = useRef('30');
    const initialMaxSize = useRef('2048');

    const { data: archives } = useTrajectoryList(enabled);
    const { data: sessions } = useTrajectorySessions(enabled);
    const archiveNow = useArchiveTrajectory();
    const clearTrajectory = useClearTrajectory();
    const download = useDownloadTrajectory();
    const downloadCurrent = useDownloadCurrentTrajectory();

    useEffect(() => {
        if (!settings) return;

        const read = (key: string) => settings.find(s => s.key === key)?.value;

        const enabledValue = read(SettingKey.TrajectoryDumpEnabled);
        if (enabledValue !== undefined) {
            queueMicrotask(() => setEnabled(enabledValue === 'true'));
        }
        const dirValue = read(SettingKey.TrajectoryDumpDir);
        if (dirValue !== undefined) {
            queueMicrotask(() => setDir(dirValue));
            initialDir.current = dirValue;
        }
        const keepValue = read(SettingKey.TrajectoryKeepPeriod);
        if (keepValue !== undefined) {
            queueMicrotask(() => setKeepPeriod(keepValue));
            initialKeepPeriod.current = keepValue;
        }
        const maxSizeValue = read(SettingKey.TrajectoryMaxSize);
        if (maxSizeValue !== undefined) {
            queueMicrotask(() => setMaxSize(maxSizeValue));
            initialMaxSize.current = maxSizeValue;
        }
    }, [settings]);

    const handleEnabledChange = (checked: boolean) => {
        setEnabled(checked);
        setSetting.mutate(
            { key: SettingKey.TrajectoryDumpEnabled, value: checked ? 'true' : 'false' },
            { onSuccess: () => toast.success(t('saved')) }
        );
    };

    const saveText = (key: string, value: string, initial: React.MutableRefObject<string>) => {
        if (value === initial.current) return;
        setSetting.mutate(
            { key, value },
            {
                onSuccess: () => {
                    toast.success(t('saved'));
                    initial.current = value;
                },
            }
        );
    };

    const handleArchiveNow = () => {
        archiveNow.mutate(undefined, {
            onSuccess: (result) => {
                toast.success(t('trajectory.archive.success', { count: result?.sessions ?? 0 }));
            },
            onError: () => toast.error(t('trajectory.archive.failed')),
        });
    };

    const handleClear = () => {
        clearTrajectory.mutate(undefined, {
            onSuccess: () => toast.success(t('trajectory.clear.success')),
            onError: () => toast.error(t('trajectory.clear.failed')),
        });
    };

    const handleDownload = (name: string) => {
        download.mutate(name, {
            onError: () => toast.error(t('trajectory.download.failed')),
        });
    };

    const handleDownloadCurrent = () => {
        downloadCurrent.mutate(undefined, {
            onError: () => toast.error(t('trajectory.download.failed')),
        });
    };

    return (
        <div className="rounded-3xl border border-border bg-card p-6 space-y-5">
            <h2 className="text-lg font-bold text-card-foreground flex items-center gap-2">
                <Route className="h-5 w-5" />
                {t('trajectory.title')}
            </h2>

            {/* 是否启用轨迹采集 */}
            <div className="flex items-center justify-between gap-4">
                <div className="flex items-center gap-3">
                    <Route className="h-5 w-5 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('trajectory.enabled.label')}</span>
                </div>
                <Switch checked={enabled} onCheckedChange={handleEnabledChange} />
            </div>

            {/* 输出目录 */}
            <div className="flex items-center justify-between gap-4">
                <div className="flex items-center gap-3">
                    <FolderOpen className="h-5 w-5 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('trajectory.dir.label')}</span>
                </div>
                <Input
                    value={dir}
                    onChange={(e) => setDir(e.target.value)}
                    onBlur={() => saveText(SettingKey.TrajectoryDumpDir, dir, initialDir)}
                    placeholder={t('trajectory.dir.placeholder')}
                    className="w-48 rounded-xl"
                    disabled={!enabled}
                />
            </div>

            {/* 归档保留天数 */}
            <div className="flex items-center justify-between gap-4">
                <div className="flex items-center gap-3">
                    <Calendar className="h-5 w-5 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('trajectory.keepPeriod.label')}</span>
                </div>
                <Input
                    type="number"
                    value={keepPeriod}
                    onChange={(e) => setKeepPeriod(e.target.value)}
                    onBlur={() => saveText(SettingKey.TrajectoryKeepPeriod, keepPeriod, initialKeepPeriod)}
                    placeholder={t('trajectory.keepPeriod.placeholder')}
                    className="w-48 rounded-xl"
                    disabled={!enabled}
                />
            </div>

            {/* 目录容量上限 */}
            <div className="flex items-center justify-between gap-4">
                <div className="flex items-center gap-3">
                    <HardDrive className="h-5 w-5 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('trajectory.maxSize.label')}</span>
                </div>
                <Input
                    type="number"
                    value={maxSize}
                    onChange={(e) => setMaxSize(e.target.value)}
                    onBlur={() => saveText(SettingKey.TrajectoryMaxSize, maxSize, initialMaxSize)}
                    placeholder={t('trajectory.maxSize.placeholder')}
                    className="w-48 rounded-xl"
                    disabled={!enabled}
                />
            </div>

            {/* 下载当前会话：打包只处理隔日文件，当天的数据靠这里随时取走 */}
            <div className="flex items-center justify-between gap-4">
                <div className="flex items-center gap-3">
                    <Download className="h-5 w-5 text-muted-foreground" />
                    <div className="flex flex-col">
                        <span className="text-sm font-medium">{t('trajectory.current.label')}</span>
                        <span className="text-xs text-muted-foreground">
                            {sessions && sessions.count > 0
                                ? t('trajectory.current.stats', {
                                    count: sessions.count,
                                    size: formatSize(sessions.size),
                                })
                                : t('trajectory.current.empty')}
                        </span>
                    </div>
                </div>
                <Button
                    variant="outline"
                    size="sm"
                    onClick={handleDownloadCurrent}
                    disabled={!enabled || downloadCurrent.isPending || !sessions || sessions.count === 0}
                    className="rounded-xl"
                >
                    {downloadCurrent.isPending
                        ? t('trajectory.current.running')
                        : t('trajectory.current.button')}
                </Button>
            </div>

            {/* 立即打包 */}
            <div className="flex items-center justify-between gap-4">
                <div className="flex items-center gap-3">
                    <Package className="h-5 w-5 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('trajectory.archive.label')}</span>
                </div>
                <Button
                    variant="outline"
                    size="sm"
                    onClick={handleArchiveNow}
                    disabled={!enabled || archiveNow.isPending}
                    className="rounded-xl"
                >
                    {archiveNow.isPending ? t('trajectory.archive.running') : t('trajectory.archive.button')}
                </Button>
            </div>

            {/* 归档列表 */}
            {enabled && archives && archives.length > 0 && (
                <div className="space-y-2">
                    <span className="text-sm font-medium">{t('trajectory.archives.label')}</span>
                    <ul className="max-h-48 space-y-1 overflow-y-auto">
                        {archives.map((archive) => (
                            <li
                                key={archive.name}
                                className="flex items-center justify-between gap-2 rounded-xl bg-muted/40 px-3 py-2"
                            >
                                <span className="truncate text-sm">{archive.date}</span>
                                <div className="flex shrink-0 items-center gap-2">
                                    <span className="text-xs text-muted-foreground">{formatSize(archive.size)}</span>
                                    <Button
                                        variant="ghost"
                                        size="sm"
                                        className="rounded-lg"
                                        onClick={() => handleDownload(archive.name)}
                                        disabled={download.isPending}
                                        aria-label={t('trajectory.download.label', { name: archive.name })}
                                    >
                                        <Download className="h-4 w-4" />
                                    </Button>
                                </div>
                            </li>
                        ))}
                    </ul>
                </div>
            )}

            {/* 清空轨迹 */}
            <div className="flex items-center justify-between gap-4">
                <div className="flex items-center gap-3">
                    <Trash2 className="h-5 w-5 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('trajectory.clear.label')}</span>
                </div>
                <Button
                    variant="destructive"
                    size="sm"
                    onClick={handleClear}
                    disabled={clearTrajectory.isPending}
                    className="rounded-xl"
                >
                    {clearTrajectory.isPending ? t('trajectory.clear.clearing') : t('trajectory.clear.button')}
                </Button>
            </div>
        </div>
    );
}
