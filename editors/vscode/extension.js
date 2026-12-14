// The extension entry point: starts `tsv lsp` and connects it to VS Code's
// diagnostics, hover, definition, completion, signature help and outline. The debugger does not
// go through here (adapter.js); this file only runs inside VS Code. No npm
// dependency: the protocol client is lspclient.js.
"use strict";
const vscode = require("vscode");
const { Client } = require("./lspclient");

let client = null;

const symbolKinds = [0, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26];

const toPos = (p) => new vscode.Position(p.line, p.character);
const toRange = (r) => new vscode.Range(toPos(r.start), toPos(r.end));
const fromPos = (p) => ({ line: p.line, character: p.character });
const docId = (d) => ({ uri: d.uri.toString() });

function activate(context) {
  const diagnostics = vscode.languages.createDiagnosticCollection("tsv");
  context.subscriptions.push(diagnostics);
  const out = vscode.window.createOutputChannel("TSX-VM");
  context.subscriptions.push(out);

  // Only the user's own settings count: a value written by a workspace (a
  // cloned project's .vscode/settings.json) never chooses the program to run.
  const set = vscode.workspace.getConfiguration("tsv").inspect("path") || {};
  const command = process.env.TSV_PATH || set.globalRemoteValue || set.globalLocalValue || set.globalValue || "tsv";
  client = new Client(command, ["lsp"], {
    onNotification(method, params) {
      if (method !== "textDocument/publishDiagnostics") return;
      const uri = vscode.Uri.parse(params.uri);
      diagnostics.set(
        uri,
        params.diagnostics.map((d) => {
          // LSP severities 1..4 are Error, Warning, Information, Hint; VS Code counts them the other way
          const x = new vscode.Diagnostic(toRange(d.range), d.message, d.severity ? d.severity - 1 : vscode.DiagnosticSeverity.Error);
          if ((d.tags || []).includes(2)) x.tags = [vscode.DiagnosticTag.Deprecated];
          x.source = d.source || "tsv";
          return x;
        })
      );
    },
    onError(err) {
      vscode.window.showWarningMessage(`TSX-VM: cannot start "${command} lsp": ${err.message}. Put tsv on PATH, set TSV_PATH or the tsv.path setting. Highlighting and the debugger still work.`);
    },
    onExit(code) {
      out.appendLine(`tsv lsp exited with ${code}`);
    },
  });
  const folder = vscode.workspace.workspaceFolders && vscode.workspace.workspaceFolders[0];
  client.start(folder ? folder.uri.fsPath : undefined);
  const ready = client.initialize(folder ? folder.uri.toString() : null).catch((e) => out.appendLine(String(e)));

  const sync = (doc) => doc.languageId === "tsv" && doc.uri.scheme === "file";
  const open = (doc) => {
    if (!sync(doc)) return;
    ready.then(() => client.notify("textDocument/didOpen", { textDocument: { uri: doc.uri.toString(), version: doc.version, languageId: "tsv", text: doc.getText() } }));
  };
  vscode.workspace.textDocuments.forEach(open);
  context.subscriptions.push(
    vscode.workspace.onDidOpenTextDocument(open),
    vscode.workspace.onDidChangeTextDocument((e) => {
      if (!sync(e.document) || e.contentChanges.length === 0) return;
      client.notify("textDocument/didChange", {
        textDocument: { uri: e.document.uri.toString(), version: e.document.version },
        contentChanges: [{ text: e.document.getText() }],
      });
    }),
    vscode.workspace.onDidCloseTextDocument((doc) => {
      if (!sync(doc)) return;
      client.notify("textDocument/didClose", { textDocument: docId(doc) });
      diagnostics.delete(doc.uri);
    })
  );

  const ask = (method, doc, pos) => ready.then(() => client.request(method, { textDocument: docId(doc), position: fromPos(pos) })).catch(() => null);
  const sel = { language: "tsv", scheme: "file" };
  context.subscriptions.push(
    vscode.languages.registerHoverProvider(sel, {
      async provideHover(doc, pos) {
        const r = await ask("textDocument/hover", doc, pos);
        if (!r) return null;
        return new vscode.Hover(new vscode.MarkdownString(r.contents.value), r.range ? toRange(r.range) : undefined);
      },
    }),
    vscode.languages.registerDefinitionProvider(sel, {
      async provideDefinition(doc, pos) {
        const r = await ask("textDocument/definition", doc, pos);
        return r ? new vscode.Location(vscode.Uri.parse(r.uri), toRange(r.range)) : null;
      },
    }),
    vscode.languages.registerCompletionItemProvider(
      sel,
      {
        async provideCompletionItems(doc, pos) {
          const r = await ask("textDocument/completion", doc, pos);
          if (!r) return [];
          return r.items.map((it) => {
            const c = new vscode.CompletionItem(it.label, it.kind - 1);
            c.detail = it.detail;
            if (it.documentation) c.documentation = new vscode.MarkdownString(it.documentation.value || it.documentation);
            if ((it.tags || []).includes(1)) c.tags = [vscode.CompletionItemTag.Deprecated];
            return c;
          });
        },
      },
      "."
    ),
    vscode.languages.registerSignatureHelpProvider(
      sel,
      {
        async provideSignatureHelp(doc, pos) {
          const r = await ask("textDocument/signatureHelp", doc, pos);
          if (!r || !r.signatures || r.signatures.length === 0) return null;
          const md = (m) => (m ? new vscode.MarkdownString(m.value || m) : undefined);
          const h = new vscode.SignatureHelp();
          h.signatures = r.signatures.map((s) => {
            const x = new vscode.SignatureInformation(s.label, md(s.documentation));
            x.parameters = (s.parameters || []).map((p) => new vscode.ParameterInformation(p.label, md(p.documentation)));
            return x;
          });
          h.activeSignature = r.activeSignature || 0;
          h.activeParameter = r.activeParameter || 0;
          return h;
        },
      },
      "(",
      ","
    ),
    vscode.languages.registerDocumentSymbolProvider(sel, {
      async provideDocumentSymbols(doc) {
        const r = await ready.then(() => client.request("textDocument/documentSymbol", { textDocument: docId(doc) })).catch(() => null);
        const conv = (s) => {
          const x = new vscode.DocumentSymbol(s.name, s.detail || "", symbolKinds[s.kind] || 12, toRange(s.range), toRange(s.selectionRange));
          x.children = (s.children || []).map(conv);
          return x;
        };
        return (r || []).map(conv);
      },
    })
  );
}

function deactivate() {
  return client ? client.stop() : undefined;
}

module.exports = { activate, deactivate };
