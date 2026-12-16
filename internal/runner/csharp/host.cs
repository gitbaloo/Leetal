// Runs a learner's C# program and reports what it does, one JSON object per line.
//
// Usage: host.dll <roslyn directory> <request.json>
//
// .NET has no counterpart to Python's settrace, so the program is rewritten
// before it is compiled: each statement gets a LeetalTrace.Step(...) call in
// front of it that passes along the local variables assigned at that point.
// Line numbers are taken from the original source, so they match the editor.
//
// Roslyn is loaded from the installed SDK, which means no NuGet and no network.
// The record format is documented in internal/trace/trace.go.
using System;
using System.Collections;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Linq;
using System.Reflection;
using System.Runtime.CompilerServices;
using System.Runtime.Loader;
using System.Text;
using System.Text.Encodings.Web;
using System.Text.Json;
using Microsoft.CodeAnalysis;
using Microsoft.CodeAnalysis.CSharp;
using Microsoft.CodeAnalysis.CSharp.Syntax;
using static Microsoft.CodeAnalysis.CSharp.SyntaxFactory;

public class Request
{
    public string mode { get; set; }
    public string code { get; set; }
    public string call { get; set; }
    public List<Case> cases { get; set; }
    public int maxSteps { get; set; }
}

public class Case
{
    public string call { get; set; }
    public string want { get; set; }
}

static class Program
{
    static int Main(string[] args)
    {
        AssemblyLoadContext.Default.Resolving += (context, name) =>
        {
            var path = Path.Combine(args[0], name.Name + ".dll");
            return File.Exists(path) ? context.LoadFromAssemblyPath(path) : null;
        };
        CultureInfo.DefaultThreadCurrentCulture = CultureInfo.CurrentCulture = CultureInfo.InvariantCulture;
        var request = JsonSerializer.Deserialize<Request>(File.ReadAllText(args[1]));
        // In its own method so that Roslyn is only needed once Resolving is set up.
        new Job(request).Run();
        return 0;
    }
}

class Job
{
    const string Globals =
        "global using System; global using System.Collections.Generic; global using System.IO; " +
        "global using System.Linq; global using System.Text; global using System.Threading; global using System.Threading.Tasks;";

    readonly Request request;

    public Job(Request request) { this.request = request; }

    public void Run()
    {
        var root = (CompilationUnitSyntax)CSharpSyntaxTree.ParseText(request.code, path: "program.cs").GetRoot();
        var hasMain = root.DescendantNodes().OfType<MethodDeclarationSyntax>().Any(m => m.Identifier.Text == "Main");
        if (!hasMain && !root.Members.OfType<GlobalStatementSyntax>().Any())
            root = AddStatements(root, new[] { EmptyStatement() }); // a file with only classes still compiles

        var original = Compile(root);
        if (ReportErrors(original, null)) return;

        if (request.mode == "check") Check(root);
        else Trace(root, original);
    }

    void Trace(CompilationUnitSyntax root, CSharpCompilation original)
    {
        if (!string.IsNullOrEmpty(request.call))
        {
            root = AddStatements(root, new[] { ParseStatement(request.call + ";") });
            original = Compile(root);
            if (ReportErrors(original, request.call)) return;
        }
        LeetalTrace.StepsLeft = request.maxSteps;
        var tree = original.SyntaxTrees.First();
        var rewriter = new Instrumenter(original.GetSemanticModel(tree), !string.IsNullOrEmpty(request.call));
        var traced = Compile((CompilationUnitSyntax)rewriter.Visit(tree.GetRoot()));
        var program = Build(traced, out var failures);
        if (program == null)
        {
            if (Environment.GetEnvironmentVariable("LEETAL_DEBUG") != null) Console.Error.WriteLine(string.Join("\n", failures));
            // Either the program has an error that only shows up when generating code,
            // or it is fine and our rewrite of it is not. In the second case, running
            // it without steps is more useful than refusing to run it.
            program = Build(original, out failures);
            if (program == null) { Report(failures); return; }
            LeetalTrace.StepsLeft = 0;
            LeetalTrace.Notice("This program uses a C# feature that Leetal cannot step through yet, so only its output is shown.");
        }
        Execute(program);
        LeetalTrace.Output();
    }

    void Check(CompilationUnitSyntax root)
    {
        var checks = new List<StatementSyntax> { ParseStatement("global::LeetalTrace.BeginChecks();") };
        for (var i = 0; i < request.cases.Count; i++)
        {
            var c = request.cases[i];
            checks.Add(ParseStatement($"global::LeetalTrace.Check({i}, () => (object)({c.call}), () => (object)({c.want}));"));
        }
        var compilation = Compile(AddStatements(root, checks));
        if (ReportErrors(compilation, request.cases.Count > 0 ? request.cases[0].call : "")) return;
        var program = Build(compilation, out var failures);
        if (program == null) Report(failures);
        else Execute(program);
    }

    // Puts statements after the program's own top-level statements, which must
    // come before any type declarations.
    static CompilationUnitSyntax AddStatements(CompilationUnitSyntax root, IEnumerable<StatementSyntax> statements)
    {
        var at = 0;
        for (var i = 0; i < root.Members.Count; i++)
            if (root.Members[i] is GlobalStatementSyntax) at = i + 1;
        return root.WithMembers(root.Members.InsertRange(at, statements.Select(s => GlobalStatement(s))));
    }

    static readonly List<MetadataReference> References =
        ((string)AppContext.GetData("TRUSTED_PLATFORM_ASSEMBLIES")).Split(Path.PathSeparator)
        .Append(typeof(Job).Assembly.Location).Distinct()
        .Select(p => (MetadataReference)MetadataReference.CreateFromFile(p)).ToList();

    static CSharpCompilation Compile(CompilationUnitSyntax root) => CSharpCompilation.Create(
        "LearnerProgram",
        new[] { CSharpSyntaxTree.Create(root, path: "program.cs", encoding: Encoding.UTF8), CSharpSyntaxTree.ParseText(Globals) },
        References,
        new CSharpCompilationOptions(OutputKind.ConsoleApplication, allowUnsafe: false, optimizationLevel: OptimizationLevel.Release));

    static List<Diagnostic> Errors(IEnumerable<Diagnostic> all) => all.Where(d => d.Severity == DiagnosticSeverity.Error).ToList();

    static void Report(List<Diagnostic> errors)
    {
        foreach (var e in errors.Take(10)) LeetalTrace.Problem(e.Location.GetLineSpan().StartLinePosition.Line + 1, e.Id + ": " + e.GetMessage());
    }

    // Errors in code that Leetal added are blamed on the call rather than a line.
    static bool ReportErrors(CSharpCompilation compilation, string addedCall)
    {
        var errors = Errors(compilation.GetDiagnostics());
        if (errors.Count == 0) return false;
        if (addedCall == null) Report(errors);
        else LeetalTrace.Problem(0, $"The test runs `{addedCall}`, but that does not fit your code: {errors[0].GetMessage()}");
        return true;
    }

    static Assembly Build(CSharpCompilation compilation, out List<Diagnostic> errors)
    {
        using var image = new MemoryStream();
        using var symbols = new MemoryStream();
        var result = compilation.Emit(image, symbols);
        errors = Errors(result.Diagnostics);
        if (!result.Success) return null;
        image.Position = symbols.Position = 0;
        return AssemblyLoadContext.Default.LoadFromStream(image, symbols);
    }

    static void Execute(Assembly program)
    {
        LeetalTrace.UserAssembly = program;
        Console.SetOut(LeetalTrace.Printed);
        Console.SetIn(TextReader.Null);
        var parameters = program.EntryPoint.GetParameters().Length == 0 ? null : new object[] { Array.Empty<string>() };
        LeetalTrace.WatchExceptions();
        try
        {
            program.EntryPoint.Invoke(null, BindingFlags.DoNotWrapExceptions, null, parameters, null);
        }
        catch (Exception e)
        {
            LeetalTrace.Problem(LeetalTrace.LineOf(e), LeetalTrace.Describe(e));
        }
    }
}

// Adds the tracing calls. Questions about meaning (which variables are assigned
// here?) are always asked about the original node, never the rewritten one.
class Instrumenter : CSharpSyntaxRewriter
{
    readonly SemanticModel model;
    readonly bool callsAfter;
    int counter;

    public Instrumenter(SemanticModel model, bool callsAfter) { this.model = model; this.callsAfter = callsAfter; }

    static int LineOf(SyntaxNode node) => node.GetLocation().GetLineSpan().StartLinePosition.Line + 1;
    static int LineOf(SyntaxToken token) => token.GetLocation().GetLineSpan().StartLinePosition.Line + 1;

    // ---- which variables can be read at a point

    string Variables(IEnumerable<ISymbol> assigned, int position, bool declaredBefore = true)
    {
        var owner = model.GetEnclosingSymbol(position);
        var inScope = new HashSet<ISymbol>(model.LookupSymbols(position), SymbolEqualityComparer.Default);
        var parts = new List<string>();
        foreach (var v in assigned)
        {
            if (v is IParameterSymbol { IsThis: true } self)
            {
                if (owner is IMethodSymbol { MethodKind: MethodKind.Ordinary or MethodKind.Constructor } m && !m.ContainingType.IsValueType)
                    parts.Add("\"this\", (object)this");
                continue;
            }
            var type = (v as ILocalSymbol)?.Type ?? (v as IParameterSymbol)?.Type;
            if (type == null || type.IsRefLikeType || type.TypeKind is TypeKind.Pointer or TypeKind.FunctionPointer or TypeKind.Delegate) continue;
            if (v.IsImplicitlyDeclared || !inScope.Contains(v)) continue;
            if (!SymbolEqualityComparer.Default.Equals(v.ContainingSymbol, owner)) continue; // belongs to an outer function
            if (declaredBefore && v.Locations[0].SourceSpan.Start > position) continue;
            var name = v.Name;
            var code = SyntaxFacts.GetKeywordKind(name) != SyntaxKind.None ? "@" + name : name;
            parts.Add($"\"{name}\", (object){code}");
        }
        return string.Concat(parts.Select(p => ", " + p));
    }

    string VariablesBefore(SyntaxNode node)
    {
        var flow = node is StatementSyntax s ? model.AnalyzeDataFlow(s) : model.AnalyzeDataFlow((ExpressionSyntax)node);
        return flow != null && flow.Succeeded ? Variables(flow.DefinitelyAssignedOnEntry, node.SpanStart) : "";
    }

    StatementSyntax Step(StatementSyntax statement) =>
        ParseStatement($"global::LeetalTrace.Step({LineOf(statement)}{VariablesBefore(statement)});");

    // ---- statements

    static bool Steps(StatementSyntax s) => s switch
    {
        BlockSyntax or LocalFunctionStatementSyntax or EmptyStatementSyntax or LabeledStatementSyntax => false,
        // These report from their condition instead, once per round.
        WhileStatementSyntax or ForStatementSyntax or ForEachStatementSyntax or DoStatementSyntax => false,
        _ => true,
    };

    bool NeedsOwnStep(StatementSyntax s) => Steps(s) || s switch
    {
        WhileStatementSyntax w => !Conditional(w.Condition),
        ForStatementSyntax f => !Conditional(f.Condition),
        _ => false,
    };

    IEnumerable<StatementSyntax> Rewrite(IEnumerable<StatementSyntax> statements)
    {
        foreach (var s in statements)
        {
            if (NeedsOwnStep(s)) yield return Step(s);
            yield return (StatementSyntax)Visit(s);
        }
    }

    BlockSyntax Body(StatementSyntax s) =>
        s is BlockSyntax block ? (BlockSyntax)Visit(block) : Block(Rewrite(new[] { s }));

    public override SyntaxNode VisitBlock(BlockSyntax node) => node.WithStatements(List(Rewrite(node.Statements)));

    public override SyntaxNode VisitSwitchSection(SwitchSectionSyntax node) => node.WithStatements(List(Rewrite(node.Statements)));

    public override SyntaxNode VisitIfStatement(IfStatementSyntax node) =>
        node.WithCondition(Expr(node.Condition)).WithStatement(Body(node.Statement)).WithElse((ElseClauseSyntax)Visit(node.Else));

    public override SyntaxNode VisitElseClause(ElseClauseSyntax node) => node.WithStatement(Body(node.Statement));

    public override SyntaxNode VisitUsingStatement(UsingStatementSyntax node) => node.WithStatement(Body(node.Statement));

    public override SyntaxNode VisitLockStatement(LockStatementSyntax node) => node.WithStatement(Body(node.Statement));

    public override SyntaxNode VisitWhileStatement(WhileStatementSyntax node) =>
        node.WithCondition(Condition(node.Condition, LineOf(node))).WithStatement(Body(node.Statement));

    public override SyntaxNode VisitDoStatement(DoStatementSyntax node) =>
        node.WithStatement(Body(node.Statement)).WithCondition(Condition(node.Condition, LineOf(node.WhileKeyword)));

    public override SyntaxNode VisitForStatement(ForStatementSyntax node) =>
        node.WithDeclaration((VariableDeclarationSyntax)Visit(node.Declaration))
            .WithInitializers(VisitList(node.Initializers))
            .WithCondition(node.Condition == null ? null : Condition(node.Condition, LineOf(node)))
            .WithIncrementors(VisitList(node.Incrementors))
            .WithStatement(Body(node.Statement));

    public override SyntaxNode VisitForEachStatement(ForEachStatementSyntax node)
    {
        var flow = model.AnalyzeDataFlow(node.Statement);
        var step = ParseStatement($"global::LeetalTrace.Step({LineOf(node)}{Variables(flow.DefinitelyAssignedOnEntry, node.Statement.SpanStart)});");
        return node.WithExpression(Expr(node.Expression)).WithStatement(Block(Body(node.Statement).Statements.Insert(0, step)));
    }

    ExpressionSyntax Expr(ExpressionSyntax e) => (ExpressionSyntax)Visit(e);

    // `while (true)` must stay constant or the compiler demands a return after it.
    bool Conditional(ExpressionSyntax condition) => condition != null && !model.GetConstantValue(condition).HasValue;

    ExpressionSyntax Condition(ExpressionSyntax condition, int line) => !Conditional(condition)
        ? Expr(condition)
        : BinaryExpression(SyntaxKind.LogicalAndExpression,
            ParseExpression($"global::LeetalTrace.Step({line}{VariablesBefore(condition)})"),
            ParenthesizedExpression(Expr(condition)));

    public override SyntaxNode VisitReturnStatement(ReturnStatementSyntax node)
    {
        if (node.Expression == null)
            return Block(ParseStatement($"global::LeetalTrace.Leave({LineOf(node)});"), node);
        if (node.Expression is RefExpressionSyntax) return node;
        var returned = (model.GetEnclosingSymbol(node.SpanStart) as IMethodSymbol)?.ReturnType;
        return node.WithExpression(Returned(node.Expression, returned, LineOf(node)));
    }

    ExpressionSyntax Returned(ExpressionSyntax value, ITypeSymbol type, int line)
    {
        if (type == null || type.IsRefLikeType) return Expr(value);
        var name = type.ToDisplayString(SymbolDisplayFormat.FullyQualifiedFormat);
        return InvocationExpression(ParseExpression($"global::LeetalTrace.Leave<{name}>"), ArgumentList(SeparatedList(new[]
        {
            Argument(LiteralExpression(SyntaxKind.NumericLiteralExpression, Literal(line))),
            Argument(Expr(value)),
        })));
    }

    // ---- functions

    // Lambdas, iterators and async methods run at times that do not fit a simple
    // call stack, so they execute normally without being stepped through.
    public override SyntaxNode VisitSimpleLambdaExpression(SimpleLambdaExpressionSyntax node) => node;
    public override SyntaxNode VisitParenthesizedLambdaExpression(ParenthesizedLambdaExpressionSyntax node) => node;
    public override SyntaxNode VisitAnonymousMethodExpression(AnonymousMethodExpressionSyntax node) => node;
    public override SyntaxNode VisitQueryExpression(QueryExpressionSyntax node) => node;
    public override SyntaxNode VisitAccessorDeclaration(AccessorDeclarationSyntax node) => node;
    public override SyntaxNode VisitPropertyDeclaration(PropertyDeclarationSyntax node) => node;
    public override SyntaxNode VisitIndexerDeclaration(IndexerDeclarationSyntax node) => node;
    public override SyntaxNode VisitOperatorDeclaration(OperatorDeclarationSyntax node) => node;
    public override SyntaxNode VisitConversionOperatorDeclaration(ConversionOperatorDeclarationSyntax node) => node;

    static bool Unusual(SyntaxTokenList modifiers, SyntaxNode body) =>
        modifiers.Any(SyntaxKind.AsyncKeyword) ||
        (body?.DescendantNodes(n => n is not (LocalFunctionStatementSyntax or AnonymousFunctionExpressionSyntax)).Any(n => n is YieldStatementSyntax) ?? false);

    public override SyntaxNode VisitMethodDeclaration(MethodDeclarationSyntax node)
    {
        if (Unusual(node.Modifiers, node.Body)) return node;
        var symbol = (IMethodSymbol)model.GetDeclaredSymbol(node);
        if (node.Body != null) return node.WithBody(Function(node.Body, symbol, LineOf(node.Identifier)));
        if (Simple(node.ExpressionBody, symbol))
            return node.WithBody(Function(node.ExpressionBody, symbol, LineOf(node.Identifier))).WithExpressionBody(null).WithSemicolonToken(default);
        return node;
    }

    public override SyntaxNode VisitLocalFunctionStatement(LocalFunctionStatementSyntax node)
    {
        if (Unusual(node.Modifiers, node.Body)) return node;
        var symbol = (IMethodSymbol)model.GetDeclaredSymbol(node);
        if (node.Body != null) return node.WithBody(Function(node.Body, symbol, LineOf(node.Identifier)));
        if (Simple(node.ExpressionBody, symbol))
            return node.WithBody(Function(node.ExpressionBody, symbol, LineOf(node.Identifier))).WithExpressionBody(null).WithSemicolonToken(default);
        return node;
    }

    public override SyntaxNode VisitConstructorDeclaration(ConstructorDeclarationSyntax node)
    {
        // Constructors that only store values are not worth stepping through.
        var plain = node.Body == null || node.Body.Statements.All(s =>
            s is ExpressionStatementSyntax { Expression: AssignmentExpressionSyntax a } && !a.DescendantNodes().OfType<InvocationExpressionSyntax>().Any());
        if (plain || node.Modifiers.Any(SyntaxKind.StaticKeyword)) return node;
        return node.WithBody(Function(node.Body, (IMethodSymbol)model.GetDeclaredSymbol(node), LineOf(node.Identifier)));
    }

    static bool Simple(ArrowExpressionClauseSyntax body, IMethodSymbol symbol) =>
        body != null && body.Expression is not (ThrowExpressionSyntax or RefExpressionSyntax) &&
        !symbol.ReturnsByRef && !symbol.ReturnsByRefReadonly && !symbol.ReturnType.IsRefLikeType;

    StatementSyntax Enter(IMethodSymbol symbol, int line, int inside)
    {
        var name = symbol.MethodKind == MethodKind.Constructor ? "new " + symbol.ContainingType.Name : symbol.Name;
        var given = symbol.Parameters.Where(p => p.RefKind != RefKind.Out).Cast<ISymbol>();
        var self = symbol.IsStatic || symbol.ContainingType.IsValueType || symbol.MethodKind == MethodKind.LocalFunction ? "" : ", \"this\", (object)this";
        return ParseStatement($"using var __leetal{counter++} = global::LeetalTrace.Enter(\"{name}\", {line}{self}{Variables(given, inside)});");
    }

    BlockSyntax Function(BlockSyntax body, IMethodSymbol symbol, int line)
    {
        var statements = new List<StatementSyntax> { Enter(symbol, line, body.OpenBraceToken.Span.End) };
        statements.AddRange(Rewrite(body.Statements));
        if (model.AnalyzeControlFlow(body) is { Succeeded: true, EndPointIsReachable: true })
        {
            var flow = model.AnalyzeDataFlow(body);
            var close = body.CloseBraceToken;
            statements.Add(ParseStatement($"global::LeetalTrace.Leave({LineOf(close)}{Variables(flow.DefinitelyAssignedOnExit, close.SpanStart)});"));
        }
        return body.WithStatements(List(statements));
    }

    BlockSyntax Function(ArrowExpressionClauseSyntax arrow, IMethodSymbol symbol, int line)
    {
        var at = LineOf(arrow.Expression);
        var given = Variables(symbol.Parameters.Where(p => p.RefKind != RefKind.Out), arrow.Expression.SpanStart);
        return Block(
            Enter(symbol, line, arrow.Expression.SpanStart),
            ParseStatement($"global::LeetalTrace.Step({at}{given});"),
            symbol.ReturnsVoid
                ? ExpressionStatement(Expr(arrow.Expression))
                : ReturnStatement(Token(SyntaxKind.ReturnKeyword).WithTrailingTrivia(Space), Returned(arrow.Expression, symbol.ReturnType, at), Token(SyntaxKind.SemicolonToken)));
    }

    public override SyntaxNode VisitCompilationUnit(CompilationUnitSyntax node)
    {
        var members = new List<MemberDeclarationSyntax>();
        var globals = node.Members.OfType<GlobalStatementSyntax>().Select(g => g.Statement).ToList();
        var last = globals.LastOrDefault(s => s is not LocalFunctionStatementSyntax);
        var added = callsAfter ? last : null; // the test call, which has no line of its own
        foreach (var member in node.Members)
        {
            if (member is not GlobalStatementSyntax g) { members.Add((MemberDeclarationSyntax)Visit(member)); continue; }
            if (NeedsOwnStep(g.Statement) && g.Statement != added) members.Add(GlobalStatement(Step(g.Statement)));
            members.Add(g.WithStatement((StatementSyntax)Visit(g.Statement)));
            if (g.Statement == last && added == null && last is not EmptyStatementSyntax)
            {
                var flow = model.AnalyzeDataFlow(last);
                if (model.AnalyzeControlFlow(last) is { EndPointIsReachable: true })
                    members.Add(GlobalStatement(ParseStatement(
                        $"global::LeetalTrace.End({LineOf(last.GetLastToken())}{Variables(flow.DefinitelyAssignedOnExit, last.Span.End, false)});")));
            }
        }
        return node.WithMembers(List(members));
    }
}

// Called by the rewritten program. Public because that program is its own assembly.
public static class LeetalTrace
{
    const int MaxItems = 64, MaxObjects = 250, MaxDepth = 200, MaxOutput = 100_000;

    sealed class Frame : IDisposable
    {
        public int Id, Line;
        public string Name;
        public object[] Vars = Array.Empty<object>();
        public void Dispose() { if (Stack.Count > 0 && Stack[^1] == this) Stack.RemoveAt(Stack.Count - 1); }
    }

    sealed class Writer : StringWriter
    {
        int size;
        public override void Write(char value) { if (size++ < MaxOutput) base.Write(value); }
        public override void Write(string value)
        {
            if (value == null) return;
            if (size < MaxOutput) base.Write(value.Length > MaxOutput - size ? value.Substring(0, MaxOutput - size) : value);
            size += value.Length;
        }
        public override void Write(char[] buffer, int index, int count) => Write(new string(buffer, index, count));
        public string Take() { var text = ToString(); GetStringBuilder().Clear(); return text; }
    }

    internal static readonly StringWriter Printed = new Writer();
    internal static Assembly UserAssembly;
    internal static int StepsLeft;

    static readonly Stream Out = new BufferedStream(Console.OpenStandardOutput(), 1 << 16);
    static readonly JsonWriterOptions Options = new() { Encoder = JavaScriptEncoder.UnsafeRelaxedJsonEscaping };
    static readonly List<Frame> Stack = new() { new Frame { Id = 1, Name = "main" } };
    static readonly Dictionary<object, int> Ids = new(ReferenceEqualityComparer.Instance);
    static int calls = 1;

    // ---- entry points for the rewritten program

    public static bool Step(int line, params object[] vars) => Update("line", line, vars);
    public static void End(int line, params object[] vars) => Update("end", line, vars);

    static bool Update(string kind, int line, object[] vars)
    {
        Stack[^1].Line = line;
        Stack[^1].Vars = vars;
        Record(kind, line);
        return true;
    }

    public static IDisposable Enter(string name, int line, params object[] vars)
    {
        var frame = new Frame { Id = ++calls, Name = name, Line = line, Vars = vars };
        Stack.Add(frame);
        if (Stack.Count > MaxDepth)
        {
            Problem(line, $"{name} has called itself {MaxDepth} levels deep. Is there a base case that stops the recursion?");
            Quit();
        }
        Record("call", line);
        return frame;
    }

    public static T Leave<T>(int line, T value)
    {
        Stack[^1].Line = line;
        Record("return", line, true, value);
        return value;
    }

    public static void Leave(int line, params object[] vars)
    {
        Stack[^1].Line = line;
        if (vars.Length > 0) Stack[^1].Vars = vars;
        Record("return", line);
    }

    public static void BeginChecks() => ((Writer)Printed).Take();

    public static void Check(int index, Func<object> call, Func<object> want)
    {
        string got = "", expected = "", error = "";
        var ok = false;
        try
        {
            expected = Show(want(), 0);
            got = Show(call(), 0);
            ok = got == expected;
        }
        catch (Exception e)
        {
            error = Describe(e);
            var line = LineOf(e);
            if (line > 0) error += $" (line {line})";
        }
        Emit(w =>
        {
            w.WriteString("k", "case"); w.WriteNumber("i", index); w.WriteBoolean("ok", ok);
            w.WriteString("got", Short(got, 400)); w.WriteString("want", Short(expected, 400));
            w.WriteString("err", error); w.WriteString("out", ((Writer)Printed).Take());
        });
    }

    // ---- reporting

    static void Quit() => Environment.Exit(0);

    static void Emit(Action<Utf8JsonWriter> write)
    {
        using (var w = new Utf8JsonWriter(Out, Options)) { w.WriteStartObject(); write(w); w.WriteEndObject(); }
        Out.WriteByte((byte)'\n');
        Out.Flush(); // so that a run killed by the time limit keeps its steps
    }

    internal static void Problem(int line, string message) =>
        Emit(w => { w.WriteString("k", "problem"); w.WriteNumber("line", line); w.WriteString("msg", message); });

    internal static void Notice(string message) => Emit(w => { w.WriteString("k", "notice"); w.WriteString("msg", message); });

    internal static void Output() => Emit(w => { w.WriteString("k", "output"); w.WriteString("out", ((Writer)Printed).Take()); });

    internal static string Describe(Exception e) => e.GetType().Name + ": " + e.Message;

    static bool recording;
    static Exception raised;
    static int raisedLine;

    // Records the state at the moment of a throw, while the calls that led to it
    // are still on the stack. By the time it is caught they are gone.
    internal static void WatchExceptions()
    {
        var main = Environment.CurrentManagedThreadId;
        AppDomain.CurrentDomain.FirstChanceException += (_, args) =>
        {
            if (recording || StepsLeft <= 0 || ReferenceEquals(raised, args.Exception) || Environment.CurrentManagedThreadId != main) return;
            raised = args.Exception;
            raisedLine = Stack[^1].Line;
            if (raisedLine > 0) Record("raise", raisedLine);
        };
    }

    // Debug symbols describe the rewritten program, so the last recorded step is
    // the reliable source while tracing. Untraced code keeps its original lines.
    internal static int LineOf(Exception e)
    {
        if (ReferenceEquals(raised, e)) return raisedLine;
        foreach (var frame in new System.Diagnostics.StackTrace(e, true).GetFrames())
            if (frame.GetMethod()?.Module.Assembly == UserAssembly && frame.GetFileName() == "program.cs") return frame.GetFileLineNumber();
        return 0;
    }

    static void Record(string kind, int line, bool returns = false, object returned = null)
    {
        recording = true;
        var queue = new Queue<object>();
        Emit(w =>
        {
            w.WriteString("k", "step"); w.WriteString("ev", kind); w.WriteNumber("line", line);
            w.WriteStartArray("stack");
            foreach (var frame in Stack)
            {
                w.WriteStartObject();
                w.WriteNumber("id", frame.Id); w.WriteString("fn", frame.Name); w.WriteNumber("line", frame.Line);
                w.WriteStartArray("vars");
                for (var i = 0; i + 1 < frame.Vars.Length; i += 2) Member(w, (string)frame.Vars[i], frame.Vars[i + 1], queue);
                w.WriteEndArray();
                w.WriteEndObject();
            }
            w.WriteEndArray();
            if (returns) { w.WritePropertyName("ret"); Value(w, returned, queue); }
            w.WriteStartArray("heap");
            var seen = new HashSet<object>(ReferenceEqualityComparer.Instance);
            while (queue.Count > 0 && seen.Count < MaxObjects)
            {
                var o = queue.Dequeue();
                if (seen.Add(o)) Heap(w, o, queue);
            }
            w.WriteEndArray();
            w.WriteString("out", ((Writer)Printed).Take());
        });
        recording = false;
        if (--StepsLeft <= 0) { Emit(w => w.WriteString("k", "limit")); Quit(); }
    }

    static void Member(Utf8JsonWriter w, string name, object value, Queue<object> queue)
    {
        w.WriteStartObject();
        w.WriteString("n", name);
        w.WritePropertyName("v");
        Value(w, value, queue);
        w.WriteEndObject();
    }

    static int Id(object o)
    {
        if (!Ids.TryGetValue(o, out var id)) Ids[o] = id = Ids.Count + 1;
        return id;
    }

    static string Short(string s, int limit = 80) => s.Length <= limit ? s : s.Substring(0, limit - 1) + "…";

    static string Plain(object value) => value switch
    {
        null => "null",
        string s => JsonSerializer.Serialize(s, new JsonSerializerOptions { Encoder = JavaScriptEncoder.UnsafeRelaxedJsonEscaping }),
        char c => "'" + c + "'",
        bool b => b ? "true" : "false",
        double d when d == Math.Floor(d) && Math.Abs(d) < 1e15 => d.ToString("0.0", CultureInfo.InvariantCulture),
        float f when f == MathF.Floor(f) && Math.Abs(f) < 1e7f => f.ToString("0.0", CultureInfo.InvariantCulture),
        IFormattable f => f.ToString(null, CultureInfo.InvariantCulture),
        _ => null,
    };

    static bool IsCollection(object o) => o is ICollection or IDictionary
        || (o is IEnumerable && o.GetType().Namespace?.StartsWith("System.Collections") == true && o.GetType().GetProperty("Count") != null)
        || IsPriorityQueue(o);

    static bool IsPriorityQueue(object o) => o.GetType().IsGenericType && o.GetType().GetGenericTypeDefinition() == typeof(PriorityQueue<,>);

    static bool IsUserObject(object o) => o.GetType().Assembly == UserAssembly && o is not Delegate && !o.GetType().IsDefined(typeof(CompilerGeneratedAttribute));

    static void Value(Utf8JsonWriter w, object value, Queue<object> queue)
    {
        w.WriteStartObject();
        w.WriteString("t", value == null ? "null" : TypeName(value.GetType()));
        var text = Plain(value);
        if (text != null) w.WriteString("v", Short(text));
        else if (!value.GetType().IsValueType && (IsCollection(value) || IsUserObject(value)))
        {
            queue.Enqueue(value);
            w.WriteNumber("r", Id(value));
        }
        // Structs and tuples are copied around, so they have no identity to point at.
        else w.WriteString("v", Short(value.GetType().IsValueType || value is ITuple ? Show(value, 0) : TypeName(value.GetType())));
        w.WriteEndObject();
    }

    static IEnumerable Items(object o) =>
        IsPriorityQueue(o) ? (IEnumerable)o.GetType().GetProperty("UnorderedItems").GetValue(o) : (IEnumerable)o;

    static bool IsSet(object o) => o.GetType().GetInterfaces().Any(i => i.IsGenericType && i.GetGenericTypeDefinition() == typeof(ISet<>));

    static void Heap(Utf8JsonWriter w, object o, Queue<object> queue)
    {
        var count = 0;
        w.WriteStartObject();
        w.WriteNumber("id", Id(o));
        w.WriteString("t", TypeName(o.GetType()));
        if (o is IDictionary map)
        {
            w.WriteString("k", "map");
            w.WriteStartArray("pairs");
            foreach (DictionaryEntry pair in map)
            {
                if (count++ >= MaxItems) continue;
                w.WriteStartObject();
                w.WritePropertyName("k"); Value(w, pair.Key, queue);
                w.WritePropertyName("v"); Value(w, pair.Value, queue);
                w.WriteEndObject();
            }
        }
        else if (o is Array { Rank: 2 } grid)
        {
            // Shown as a list of rows. Rows get ids of their own, tied to the grid.
            w.WriteString("k", "list");
            w.WriteStartArray("items");
            foreach (var row in Rows(grid)) { if (count++ < MaxItems) Value(w, row, queue); }
        }
        else if (IsCollection(o))
        {
            w.WriteString("k", IsSet(o) ? "set" : "list");
            w.WriteStartArray("items");
            foreach (var item in Items(o)) if (count++ < MaxItems) Value(w, item, queue);
        }
        else
        {
            w.WriteString("k", "object");
            w.WriteStartArray("fields");
            foreach (var (name, value) in Fields(o)) if (count++ < MaxItems) Member(w, name, value, queue);
        }
        w.WriteEndArray();
        if (count > MaxItems) w.WriteNumber("more", count - MaxItems);
        w.WriteEndObject();
    }

    static readonly ConditionalWeakTable<Array, object[][]> GridRows = new();

    static object[][] Rows(Array grid)
    {
        var rows = GridRows.GetValue(grid, g => Enumerable.Range(0, g.GetLength(0)).Select(_ => new object[g.GetLength(1)]).ToArray());
        for (var r = 0; r < rows.Length; r++)
            for (var c = 0; c < rows[r].Length; c++)
                rows[r][c] = grid.GetValue(r + grid.GetLowerBound(0), c + grid.GetLowerBound(1));
        return rows;
    }

    static IEnumerable<(string, object)> Fields(object o)
    {
        var types = new Stack<Type>();
        for (var t = o.GetType(); t != null && t != typeof(object) && t != typeof(ValueType); t = t.BaseType) types.Push(t);
        foreach (var t in types)
            foreach (var f in t.GetFields(BindingFlags.Instance | BindingFlags.Public | BindingFlags.NonPublic | BindingFlags.DeclaredOnly))
            {
                var value = f.GetValue(o);
                if (value is Delegate) continue;
                var name = f.Name;
                if (name.StartsWith('<')) // a property's backing field is named <Name>k__BackingField
                {
                    var end = name.IndexOf('>');
                    if (end <= 1) continue;
                    name = name.Substring(1, end - 1);
                }
                yield return (name, value);
            }
    }

    static string TypeName(Type t)
    {
        if (t.IsArray) return TypeName(t.GetElementType()) + "[" + new string(',', t.GetArrayRank() - 1) + "]";
        if (Nullable.GetUnderlyingType(t) is { } inner) return TypeName(inner) + "?";
        if (t.IsGenericType)
        {
            var name = t.Name.Contains('`') ? t.Name.Substring(0, t.Name.IndexOf('`')) : t.Name;
            var args = string.Join(", ", t.GetGenericArguments().Select(TypeName));
            return name == "ValueTuple" ? "(" + args + ")" : name + "<" + args + ">";
        }
        return Type.GetTypeCode(t) switch
        {
            _ when t.IsEnum => t.Name,
            TypeCode.Int32 => "int", TypeCode.Int64 => "long", TypeCode.Double => "double", TypeCode.Single => "float",
            TypeCode.Boolean => "bool", TypeCode.Char => "char", TypeCode.String => "string", TypeCode.Decimal => "decimal",
            TypeCode.Byte => "byte", TypeCode.Int16 => "short", TypeCode.UInt32 => "uint", TypeCode.UInt64 => "ulong",
            _ => t == typeof(object) ? "object" : t.Name,
        };
    }

    // A readable form of any value. Equal text is what makes a test pass, so
    // int[] and List<int> with the same numbers count as equal, as do 1 and 1L.
    static string Show(object o, int depth)
    {
        if (Plain(o) is { } text) return text;
        if (depth > 60) return "…";
        if (o is IDictionary map)
        {
            var pairs = new List<string>();
            foreach (DictionaryEntry p in map) pairs.Add(Show(p.Key, depth + 1) + ": " + Show(p.Value, depth + 1));
            pairs.Sort(StringComparer.Ordinal);
            return "{" + string.Join(", ", pairs) + "}";
        }
        if (o is ITuple tuple) return "(" + string.Join(", ", Enumerable.Range(0, tuple.Length).Select(i => Show(tuple[i], depth + 1))) + ")";
        if (o is IEnumerable || IsPriorityQueue(o))
        {
            var items = Items(o).Cast<object>().Take(10_000).Select(i => Show(i, depth + 1)).ToList();
            if (!IsSet(o)) return "[" + string.Join(", ", items) + "]";
            items.Sort(StringComparer.Ordinal);
            return "{" + string.Join(", ", items) + "}";
        }
        if (!IsUserObject(o)) return o.ToString();
        return TypeName(o.GetType()) + " { " + string.Join(", ", Fields(o).Select(f => f.Item1 + " = " + Show(f.Item2, depth + 1))) + " }";
    }
}
