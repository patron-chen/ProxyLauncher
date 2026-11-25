using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Shapes;

namespace ProxyLauncherGui;

public partial class SettingRow : UserControl
{
    private const string Inherit = "继承默认";
    private const string Custom = "自定义";
    private const string Off = "关闭";
    private string _defaultValue = string.Empty;

    public SettingRow()
    {
        InitializeComponent();
        ModeBox.SelectionChanged += (_, _) => Refresh();
        ValueBox.TextChanged += (_, _) => Refresh();
        ValueList.SelectionChanged += (_, _) => Refresh(ValueList.SelectedItem as string);
        ValueList.AddHandler(TextBoxBase.TextChangedEvent, new TextChangedEventHandler((_, e) =>
        {
            Refresh((e.OriginalSource as TextBox)?.Text);
        }));
    }

    internal void Configure(string name, string example, string? value, string defaultValue = "", bool allowInherit = true)
    {
        FieldLabel.Text = name;
        ValueBox.ToolTip = example;
        ValueList.ToolTip = example;
        _defaultValue = defaultValue;
        AutomationProperties.SetName(ModeBox, name + "模式");
        AutomationProperties.SetName(ValueBox, name);
        AutomationProperties.SetName(ValueList, name);
        ModeBox.ItemsSource = allowInherit ? new[] { Inherit, Custom, Off } : [Custom, Off];
        ValueBox.Text = value ?? defaultValue;
        ModeBox.SelectedItem = value is null && allowInherit ? Inherit : string.IsNullOrEmpty(value) ? Off : Custom;
        Refresh();
    }

    internal void SetSuggestions(IReadOnlyList<string> values)
    {
        ValueList.ItemsSource = values;
        ValueList.Text = ValueBox.Text;
        ValueList.Visibility = Visibility.Visible;
        ValueBox.Visibility = Visibility.Collapsed;
        Refresh();
    }

    internal string? Read()
    {
        return ModeBox.SelectedItem switch
        {
            Inherit => null,
            Off => string.Empty,
            _ => Input.Trim() is { Length: > 0 } value
                ? value
                : throw new InvalidOperationException($"请输入{FieldLabel.Text}，或选择「关闭」。")
        };
    }

    private string Input => ValueList.Visibility == Visibility.Visible ? ValueList.Text : ValueBox.Text;

    private void Refresh(string? edited = null)
    {
        var mode = ModeBox.SelectedItem as string;
        ValueBox.IsEnabled = ValueList.IsEnabled = mode == Custom;
        var current = mode == Inherit ? _defaultValue : mode == Off ? string.Empty : edited ?? Input;
        var hasValue = !string.IsNullOrWhiteSpace(current);
        Effective.Text = hasValue
            ? "生效值 · " + current
            : mode == Custom ? "等待输入" : "生效值 · 关闭";
        EffectiveDot.SetResourceReference(Shape.FillProperty, hasValue ? "AccentBright" : "Muted");
    }
}
