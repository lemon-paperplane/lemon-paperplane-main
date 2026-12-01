// 启动项上的「取回」按钮（docs/remote.md 7.5）：设了取回规则的运行配置才有。
// 平时是 download 图标按钮（点 = 立即取回）；正在取回时变成进度环（悬停看「正在取回 2/3 个文件 · 45%」，点击取消）。
using System;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using System.Windows.Shapes;
using PaperplaneKit;
using static LemonPaperplane.UI;

namespace LemonPaperplane;

/// <summary>启动项的取回按钮（只订阅 FetchStore，取回进度变化只重建这一小块）。</summary>
internal sealed class FetchButton : PPView
{
    private readonly string _projectId;
    private readonly string _configId;
    private readonly string _configName;

    public FetchButton(string projectId, string configId, string configName)
    {
        _projectId = projectId;
        _configId = configId;
        _configName = configName;
        Observe(FetchStore.Shared, nameof(FetchStore.Version));
    }

    protected override UIElement Build()
    {
        var store = FetchStore.Shared;
        var pid = _projectId;
        var cid = _configId;
        if (store.Active(pid, cid) is { } job)
        {
            var pct = job.Percent;
            var tip = (pct < 0 ? L.T("launch.fetch.preparing") : L.T("launch.fetch.progress", job.DoneFiles, job.Files, pct)) + "\n" + L.T("launch.fetch.cancel");
            FrameworkElement indicator = pct < 0 ? new PPSpinner(M.IconSmall) : new FetchProgressRing(pct / 100.0, M.IconSmall);
            var id = job.Id;
            var box = Box(indicator.HCenter().VCenter()).Size(M.IconButtonSmall, M.IconButtonSmall).Rounded(M.RadiusSM).Bg(ColorToken.Clear)
                .Tip(tip).A11y(L.T("launch.fetch.cancel")).Id("launch.fetch." + cid);
            box.OnHover(h => box.Bg(h ? ColorToken.BgHover : ColorToken.Clear));
            box.OnClick(() => Actions.FetchCancel(id));
            return box;
        }
        var help = L.T("launch.fetch.now");
        if (store.Last(pid, cid) is { EndedAt: { } at } last)
        {
            var what = last.State == FetchJobState.Succeeded ? Format.Bytes(last.Bytes) : last.State == FetchJobState.Failed ? (last.Error ?? "") : "";
            help += "\n" + L.T("launch.fetch.last", VCSDate.Short(at) + (what.Length > 0 ? " · " + what : ""));
        }
        var name = _configName;
        return new PPIconButton("download", help, () => Actions.FetchNow(pid, cid, name), size: M.IconButtonSmall, iconSize: M.IconSmall)
            .Id("launch.fetch." + cid);
    }
}

/// <summary>确定进度的小圆环（底圈 + 进度弧，颜色用设计变量，切换主题自动更新）。</summary>
internal sealed class FetchProgressRing : Grid
{
    public FetchProgressRing(double fraction, double size)
    {
        Width = Height = size;
        var stroke = Math.Max(1.5, size / 7);
        var track = new Ellipse { StrokeThickness = stroke, Width = size, Height = size };
        track.SetResourceReference(Shape.StrokeProperty, ColorToken.Border);
        Children.Add(track);
        var f = Math.Max(0, Math.Min(1, fraction));
        if (f <= 0) return;
        var r = (size - stroke) / 2;
        var c = new Point(size / 2, size / 2);
        Shape arc;
        if (f >= 0.999)
        {
            arc = new Ellipse { Width = size, Height = size };
        }
        else
        {
            var angle = f * 2 * Math.PI;
            var start = new Point(c.X, c.Y - r);
            var end = new Point(c.X + r * Math.Sin(angle), c.Y - r * Math.Cos(angle));
            var fig = new PathFigure { StartPoint = start, IsClosed = false };
            fig.Segments.Add(new ArcSegment(end, new Size(r, r), 0, f > 0.5, SweepDirection.Clockwise, true));
            arc = new Path { Data = new PathGeometry(new[] { fig }) };
        }
        arc.StrokeThickness = stroke;
        arc.StrokeStartLineCap = arc.StrokeEndLineCap = PenLineCap.Round;
        arc.SetResourceReference(Shape.StrokeProperty, ColorToken.Accent);
        Children.Add(arc);
    }
}
