// 运行配置对话框里的「完成后取回」分组（docs/remote.md 7.5）：
// 时机、要取回的文件（服务器上，存在服务器的工程上：fetch.setSpec）、取回到这台电脑（本机文件夹与保留次数，只存在这台电脑上：fetch.setTarget）。
// 规则改动后停 0.6 秒用 fetch.match 预览现在匹配到的文件。选文件夹永远用本机的系统对话框（连着远程服务器也一样：文件取回到这台电脑）。
using System;
using System.Collections.Generic;
using System.Linq;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Threading;
using PaperplaneKit;
using static LemonPaperplane.UI;

namespace LemonPaperplane;

/// <summary>「完成后取回」分组。对话框持有同一个实例（输入框跨重建保留），保存时调 Save。</summary>
public sealed class RunConfigFetchSection : PPView
{
    private sealed class RuleRow
    {
        public string Id = Guid.NewGuid().ToString("N");
        public string Path = "";
        public string Into = "";
    }

    /// <summary>「保留」下拉里的次数（0 = 全部保留）。</summary>
    private static readonly int[] KeepChoices = { 0, 1, 3, 5, 10, 20 };

    private readonly string _projectId;
    /// <summary>从哪个运行配置读已有设置（编辑 / 复制时）；新建时为 null。</summary>
    private readonly string? _sourceConfigId;
    /// <summary>复制：读来的设置要写到新配置上，所以「原值」按空算。</summary>
    private readonly bool _duplicate;
    private readonly Func<string> _configName;
    private readonly AppModel _app = AppModel.Shared;

    private string _when = FetchWhen.Success;
    private List<RuleRow> _rows = new();
    private string _dir = "";
    private int _keep;
    private bool _dirTouched;
    /// <summary>已经向服务器 / 本机取过一次已有设置（对话框重建时会把本视图摘下再放回，不能重复取，否则会盖掉用户的改动）</summary>
    private bool _loaded;

    // 原值（只在有变化时才写）
    private List<FetchRule> _initRules = new();
    private string _initWhen = FetchWhen.Success;
    private string _initDir = "";
    private int _initKeep;

    // 预览；手输本机文件夹时停一下再重建（更新文件夹名示例、保留次数是否可选）
    private readonly DispatcherTimer _debounce;
    private readonly DispatcherTimer _dirDebounce;
    private int _previewGen;
    private bool _matching;
    private FetchMatch? _match;
    private string? _matchError;
    private bool _expanded;

    private PPTextField? _dirField;

    public RunConfigFetchSection(Project project, string? sourceConfigId, bool duplicate, Func<string> configName)
    {
        _projectId = project.Id;
        _sourceConfigId = sourceConfigId;
        _duplicate = duplicate;
        _configName = configName;
        _debounce = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(600) };
        _debounce.Tick += (_, _) =>
        {
            _debounce.Stop();
            _ = Preview();
        };
        _dirDebounce = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(500) };
        _dirDebounce.Tick += (_, _) =>
        {
            _dirDebounce.Stop();
            Invalidate();
        };
        // 先用工程里带的规则显示，打开后再向服务器取一次最新的
        if (sourceConfigId != null && project.Fetch.TryGetValue(sourceConfigId, out var spec)) ApplySpec(spec);
    }

    private void ApplySpec(FetchSpec? spec)
    {
        var rules = spec?.Rules ?? new List<FetchRule>();
        _when = FetchWhen.Normalize(spec?.When);
        _rows = rules.Select(r => new RuleRow { Path = r.Path, Into = r.Into ?? "" }).ToList();
        if (!_duplicate)
        {
            _initRules = rules.Select(r => new FetchRule { Path = r.Path, Into = string.IsNullOrEmpty(r.Into) ? null : r.Into }).ToList();
            _initWhen = _when;
        }
    }

    protected override void OnAppear()
    {
        if (_loaded) return;
        _loaded = true;
        _ = Load();
        if (Rules().Any(r => !r.IsExclude)) _ = Preview();
    }

    private async Task Load()
    {
        if (_sourceConfigId is not { } cid || _app.Api is not { } api) return;
        try
        {
            var spec = await api.FetchSpecAsync(_projectId, cid);
            var pathsBefore = string.Join("\n", _rows.Select(r => r.Path + "\t" + r.Into));
            var fromProject = string.Join("\n", _initRules.Select(r => r.Path + "\t" + (r.Into ?? "")));
            // 用户还没改过才换成服务器上最新的
            if (_duplicate || pathsBefore == fromProject) ApplySpec(spec);
        }
        catch { /* 旧内核：没有取回 */ }
        try
        {
            var t = await api.FetchTargetAsync(_projectId, cid);
            if (t != null && !_dirTouched)
            {
                _dir = t.Dir;
                _keep = t.Keep;
                if (!_duplicate)
                {
                    _initDir = t.Dir;
                    _initKeep = t.Keep;
                }
                _dirField?.Sync();
            }
        }
        catch { }
        Invalidate();
        if (Rules().Any(r => !r.IsExclude)) _ = Preview();
    }

    /// <summary>规范化的规则：去掉空行，路径和「放到」两边去空格。</summary>
    private List<FetchRule> Rules() =>
        _rows.Select(r => new FetchRule { Path = r.Path.Trim(), Into = r.Into.Trim().Length == 0 ? null : r.Into.Trim() })
             .Where(r => r.Path.Length > 0 && r.Path != "!").ToList();

    private static bool SameRules(List<FetchRule> a, List<FetchRule> b) =>
        a.Count == b.Count && a.Zip(b, (x, y) => x.Path == y.Path && (x.Into ?? "") == (y.Into ?? "")).All(v => v);

    /// <summary>保存前检查：只设了本机文件夹、没写要取回的文件时返回提示。</summary>
    public string? Validate() =>
        _dir.Trim().Length > 0 && !Rules().Any(r => !r.IsExclude) ? L.T("runconfig.fetch.needRules") : null;

    /// <summary>保存（运行配置已经建好 / 改好之后调用）：规则有变化写服务器，本机设置有变化写这台电脑。renamed：改了名字（取回文件夹用新名字）。</summary>
    public async Task Save(ApiClient api, string configId, string configName, bool renamed)
    {
        var rules = Rules();
        var when = FetchWhen.Normalize(_when);
        if (!SameRules(rules, _initRules) || (rules.Count > 0 && when != _initWhen))
            await api.FetchSetSpecAsync(_projectId, configId, rules, when);
        var dir = _dir.Trim();
        var keep = dir.Length > 0 ? _keep : 0;
        if (dir != _initDir || (dir.Length > 0 && (keep != _initKeep || renamed)))
            await api.FetchSetTargetAsync(_projectId, configId, dir, keep, configName);
    }

    // MARK: 预览

    private void RulesChanged()
    {
        _debounce.Stop();
        _debounce.Start();
    }

    private async Task Preview()
    {
        var rules = Rules();
        var gen = ++_previewGen;
        if (!rules.Any(r => !r.IsExclude) || _app.Api is not { } api)
        {
            _matching = false;
            _match = null;
            _matchError = null;
            Invalidate();
            return;
        }
        _matching = true;
        Invalidate();
        try
        {
            var m = await api.FetchMatchAsync(_projectId, null, rules);
            if (gen != _previewGen) return;
            _match = m;
            _matchError = null;
        }
        catch (Exception e)
        {
            if (gen != _previewGen) return;
            _match = null;
            _matchError = e.Message;
        }
        _matching = false;
        Invalidate();
    }

    // MARK: 界面

    private static Stack Row(UIElement label, UIElement control, bool top = false)
    {
        var l = label is FrameworkElement fe ? fe.W(M.FormLabelWidth).Shrink(false) : label;
        if (top && l is FrameworkElement lf)
        {
            lf.VerticalAlignment = VerticalAlignment.Top;
            lf.Margin = new Thickness(0, 6, 0, 0);
        }
        var row = HStack(M.Md, l, control is FrameworkElement c ? c.Flex() : control);
        if (top) row.Align = CrossAlign.Start;
        return row;
    }

    private static string WhenTitle(string w) => w switch
    {
        FetchWhen.Always => L.T("runconfig.fetch.when.always"),
        FetchWhen.Manual => L.T("runconfig.fetch.when.manual"),
        _ => L.T("runconfig.fetch.when.success"),
    };

    protected override UIElement Build()
    {
        var col = VStack(M.Md);
        col.Align = CrossAlign.Stretch;
        col.Children.Add(HStack(M.Xs, Text(L.T("runconfig.fetch"), Typo.BodyStrong), new PPInfoButton(L.T("runconfig.fetch.info"))));

        // 时机
        var when = new PPDropdown<string>(FetchWhen.All.Select(w => new DropdownOption<string>(w, WhenTitle(w))),
            Bind.Of(() => _when, v => _when = v)).Id("runconfig.fetch.when");
        col.Children.Add(Row(Text(L.T("runconfig.fetch.when")), HStack(0, when, Spacer())));

        // 要取回的文件：每行 路径 + 放到 + 删除；底部「添加」；下面是预览
        var rules = VStack(M.Xs);
        rules.Align = CrossAlign.Stretch;
        foreach (var r in _rows)
        {
            var row = r;
            var path = Keep("p" + row.Id, () => new PPTextField(L.T("runconfig.fetch.path.placeholder"),
                Bind.Of(() => row.Path, v => { row.Path = v; RulesChanged(); }), mono: true).Key("fetch.rule.path." + row.Id));
            var into = Keep("i" + row.Id, () => new PPTextField(L.T("runconfig.fetch.into.placeholder"),
                Bind.Of(() => row.Into, v => { row.Into = v; RulesChanged(); }), mono: true).Key("fetch.rule.into." + row.Id));
            var remove = new PPIconButton("x", L.T("runconfig.fetch.removeRule"), () =>
            {
                _rows.Remove(row);
                Invalidate();
                RulesChanged();
            }, size: M.IconButtonSmall, iconSize: M.IconSmall);
            var g = new Grid();
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(M.Sm) });
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(M.Xs) });
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(120) });
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(M.Xs) });
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
            g.Children.Add(path.At(0, 0));
            g.Children.Add(Text(L.T("runconfig.fetch.into"), Typo.Small, ColorToken.TextSecondary).VCenter().At(0, 2));
            g.Children.Add(into.At(0, 4));
            g.Children.Add(remove.VCenter().At(0, 6));
            rules.Children.Add(g);
        }
        rules.Children.Add(new PPButton(L.T("runconfig.fetch.addRule"), () => { _rows.Add(new RuleRow()); Invalidate(); },
            icon: "plus", kind: PPButtonKind.Ghost, size: PPButtonSize.Small).Left().Id("runconfig.fetch.add"));
        if (PreviewView() is { } preview) rules.Children.Add(preview);
        var filesLabel = HStack(M.Xs, Text(L.T("runconfig.fetch.files")), new PPInfoButton(L.T("runconfig.fetch.files.info")));
        col.Children.Add(Row(filesLabel, rules, top: true));

        // 取回到这台电脑：本机文件夹 + 选择…（本机系统对话框）+ 不取回到这台电脑
        _dirField = Keep("dir", () => new PPTextField(L.T("runconfig.fetch.dir.placeholder"),
            Bind.Of(() => _dir, v =>
            {
                _dir = v;
                _dirTouched = true;
                _dirDebounce.Stop();
                _dirDebounce.Start();
            }), mono: true).Key("runconfig.fetch.dir"));
        var choose = new PPButton(L.T("runconfig.fetch.dir.choose"), ChooseDir, size: PPButtonSize.Small).Id("runconfig.fetch.choose");
        var dirRow = HStack(M.Sm, _dirField.Flex(), choose);
        if (_dir.Trim().Length > 0)
            dirRow.Children.Add(new PPIconButton("x", L.T("runconfig.fetch.dir.clear"), () =>
            {
                _dir = "";
                _dirTouched = true;
                _dirField?.Sync();
                Invalidate();
            }, size: M.IconButtonSmall, iconSize: M.IconSmall).Id("runconfig.fetch.clear"));
        var dirCol = VStack(M.Xs, dirRow);
        dirCol.Align = CrossAlign.Stretch;
        if (_dir.Trim().Length > 0)
            dirCol.Children.Add(Text(L.T("runconfig.fetch.dir.hint", ExampleFolder()), Typo.Caption, ColorToken.TextTertiary));
        else if (Rules().Any(r => !r.IsExclude))
            dirCol.Children.Add(Text(L.T("runconfig.fetch.dir.none"), Typo.Caption, ColorToken.TextTertiary));
        col.Children.Add(Row(Text(L.T("runconfig.fetch.dir")), dirCol, top: true));

        // 保留：全部保留 / 最近 N 次
        var keeps = KeepChoices.Contains(_keep) ? KeepChoices : KeepChoices.Concat(new[] { _keep }).OrderBy(x => x).ToArray();
        var keep = new PPDropdown<int>(keeps.Select(k => new DropdownOption<int>(k, k == 0 ? L.T("runconfig.fetch.keep.all") : L.T("runconfig.fetch.keep.recent", k))),
            Bind.Of(() => _keep, v => _keep = v)).Id("runconfig.fetch.keep");
        if (_dir.Trim().Length == 0) keep.IsEnabled = false;
        col.Children.Add(Row(HStack(M.Xs, Text(L.T("runconfig.fetch.keep")), new PPInfoButton(L.T("runconfig.fetch.keep.info"))), HStack(0, keep, Spacer())));
        return col;
    }

    /// <summary>预览行：正在匹配 / 匹配到 N 个文件共多大（可展开清单）/ 没匹配到；没匹配到文件的规则单独标出。</summary>
    private UIElement? PreviewView()
    {
        if (!Rules().Any(r => !r.IsExclude)) return null;
        var col = VStack(M.Xxs);
        col.Align = CrossAlign.Stretch;
        if (_matching && _match == null)
        {
            col.Children.Add(HStack(M.Xs, new PPSpinner(M.IconSmall), Text(L.T("runconfig.fetch.preview.loading"), Typo.Small, ColorToken.TextTertiary)));
        }
        else if (_matchError != null)
        {
            col.Children.Add(Paragraph(_matchError, Typo.Small, ColorToken.Danger));
        }
        else if (_match is { } m)
        {
            if (m.Files.Count == 0)
            {
                col.Children.Add(Text(L.T("runconfig.fetch.preview.none"), Typo.Small, ColorToken.TextTertiary).Id("runconfig.fetch.preview"));
            }
            else
            {
                var line = HStack(M.Sm,
                    Text(L.T("runconfig.fetch.preview", m.Files.Count, Format.Bytes(m.Bytes)), Typo.Small, ColorToken.TextSecondary).Id("runconfig.fetch.preview"),
                    new PPLink(_expanded ? L.T("runconfig.fetch.preview.hide") : L.T("runconfig.fetch.preview.show"), () => { _expanded = !_expanded; Invalidate(); })
                        .Id("runconfig.fetch.preview.toggle"),
                    _matching ? new PPSpinner(M.IconSmall) : null);
                col.Children.Add(line);
                if (_expanded) col.Children.Add(FileList(m));
            }
            foreach (var u in m.Unmatched)
                col.Children.Add(HStack(M.Xs, new PPIcon("circle-alert", M.IconSmall, ColorToken.Warning), TextMiddle(L.T("runconfig.fetch.preview.unmatched", u), Typo.Small, ColorToken.Warning)));
            if (m.Truncated) col.Children.Add(Text(L.T("runconfig.fetch.preview.truncated"), Typo.Small, ColorToken.TextTertiary));
        }
        col.Margin = new Thickness(0, M.Xxs, 0, 0);
        return col;
    }

    /// <summary>匹配到的文件清单（放进取回文件夹的位置 + 大小），最多显示 200 个。</summary>
    private static UIElement FileList(FetchMatch m)
    {
        var list = VStack(0);
        list.Align = CrossAlign.Stretch;
        foreach (var f in m.Files.Take(200))
            list.Children.Add(HStack(M.Md, TextMiddle(f.Dest, Typo.MonoSmall).Shrink(), Spacer(), Text(Format.Bytes(f.Size), Typo.Small, ColorToken.TextTertiary).Shrink(false))
                .H(22));
        var sv = Scroll(Box(list).Pad(M.Sm, M.Xs)).Key("runconfig.fetch.files");
        sv.MaxHeight = 160;
        return Box(sv).Rounded(M.RadiusMD).Outline(ColorToken.Border).Bg(ColorToken.BgSubtle).Id("runconfig.fetch.fileList");
    }

    private void ChooseDir()
    {
        var initial = _dir.Trim().Length > 0 && System.IO.Directory.Exists(_dir.Trim()) ? _dir.Trim() : null;
        if (ImportFlow.ChooseFolder(L.T("runconfig.fetch.dir"), initial) is not { } p) return;
        _dir = p;
        _dirTouched = true;
        _dirField?.Sync();
        Invalidate();
    }

    /// <summary>文件夹名示例：和内核一样把运行配置名里两边系统都不能用的字符换成 _，后面跟日期时间。</summary>
    private string ExampleFolder()
    {
        var name = new string((_configName() ?? "").Trim().Select(c => c < 32 || "<>:\"/\\|?*".IndexOf(c) >= 0 ? '_' : c).ToArray()).Trim('.', ' ');
        if (name.Length > 60) name = name.Substring(0, 60);
        if (name.Length == 0) name = "fetch";
        return name + "_" + DateTime.Now.ToString("yyyyMMdd-HHmmss");
    }
}
