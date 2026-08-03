import { useEffect, useRef, useState } from 'react';
import { useTranslations } from 'use-intl';
import { Route, FolderOpen, Calendar, HardDrive, Trash2 } from 'lucide-react';
import { Input } from '@/components/ui/input';
import { Switch } from '@/components/ui/switch';
import { Button } from '@/components/ui/button';
import { useSettingList, useSetSetting, SettingKey } from '@/api/endpoints/setting';
import { useClearTrajectory } from '@/api/endpoints/trajectory';
import { toast } from '@/components/common/Toast';

/**
 * 轨迹采集设置
 *
 * 这里只管配置和清空；按天浏览、下载在「轨迹」页面。
 */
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

    const clearTrajectory = useClearTrajectory();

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

    const handleClear = () => {
        clearTrajectory.mutate(undefined, {
            onSuccess: () => toast.success(t('trajectory.clear.success')),
            onError: () => toast.error(t('trajectory.clear.failed')),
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
