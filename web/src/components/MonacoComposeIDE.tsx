import { useEffect, useRef } from 'react';
import * as monaco from 'monaco-editor';
import { configureMonacoYaml } from 'monaco-yaml';
import EditorWorker from 'monaco-editor/esm/vs/editor/editor.worker?worker';
import YamlWorker from 'monaco-yaml/yaml.worker?worker';

let yamlConfigured = false;

function ensureMonacoSetup() {
  if (yamlConfigured) return;
  yamlConfigured = true;
  (self as unknown as { MonacoEnvironment: unknown }).MonacoEnvironment = {
    getWorker(_moduleId: string, label: string) {
      if (label === 'yaml') {
        return new YamlWorker();
      }
      return new EditorWorker();
    },
  };
  configureMonacoYaml(monaco, {
    enableSchemaRequest: false,
    validate: true,
    hover: true,
    completion: true,
    schemas: [
      {
        uri: 'https://compose-spec.io/schema/compose-spec.json',
        fileMatch: ['*compose*.yaml', '*compose*.yml'],
        schema: {
          type: 'object',
          properties: {
            name: { type: 'string' },
            version: { type: 'string' },
            services: {
              type: 'object',
              additionalProperties: {
                type: 'object',
                properties: {
                  image: { type: 'string' },
                  build: { type: ['string', 'object'] },
                  container_name: { type: 'string' },
                  command: { type: ['string', 'array'] },
                  entrypoint: { type: ['string', 'array'] },
                  ports: { type: 'array', items: { type: ['string', 'object'] } },
                  expose: { type: 'array', items: { type: ['string', 'number'] } },
                  volumes: { type: 'array', items: { type: ['string', 'object'] } },
                  environment: { type: ['object', 'array'] },
                  env_file: { type: ['string', 'array'] },
                  depends_on: { type: ['array', 'object'] },
                  networks: { type: ['array', 'object'] },
                  restart: { type: 'string', enum: ['no', 'always', 'on-failure', 'unless-stopped'] },
                  healthcheck: { type: 'object' },
                  deploy: { type: 'object' },
                  labels: { type: ['object', 'array'] },
                  logging: { type: 'object' },
                },
              },
            },
            networks: { type: 'object' },
            volumes: { type: 'object' },
            secrets: { type: 'object' },
            configs: { type: 'object' },
          },
        },
      },
    ],
  });
}

interface MonacoComposeIDEProps {
  stackId: string;
  filename: string;
  language: 'yaml' | 'ini';
  value: string;
  readOnly?: boolean;
  height?: string;
  onChange?: (next: string) => void;
}

export function MonacoComposeIDE({
  stackId,
  filename,
  language,
  value,
  readOnly = false,
  height = '420px',
  onChange,
}: MonacoComposeIDEProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const editorRef = useRef<monaco.editor.IStandaloneCodeEditor | null>(null);
  const onChangeRef = useRef(onChange);
  onChangeRef.current = onChange;

  useEffect(() => {
    ensureMonacoSetup();
    if (!containerRef.current) return;

    const uri = monaco.Uri.parse(`file:///stacks/${stackId}/${filename}`);
    let model = monaco.editor.getModel(uri);
    if (!model || model.isDisposed()) {
      model = monaco.editor.createModel(value, language, uri);
    } else if (model.getValue() !== value) {
      model.setValue(value);
    }

    const editor = monaco.editor.create(containerRef.current, {
      model,
      theme: 'vs-dark',
      automaticLayout: true,
      minimap: { enabled: false },
      fontSize: 13,
      tabSize: 2,
      readOnly,
      scrollBeyondLastLine: false,
      wordWrap: 'on',
    });
    editorRef.current = editor;

    const sub = editor.onDidChangeModelContent(() => {
      onChangeRef.current?.(editor.getValue());
    });

    return () => {
      sub.dispose();
      editor.dispose();
      if (model && !model.isDisposed()) {
        model.dispose();
      }
      editorRef.current = null;
    };
  }, [stackId, filename, language, readOnly]);

  useEffect(() => {
    const ed = editorRef.current;
    if (!ed || ed.hasTextFocus()) return;
    const model = ed.getModel();
    if (model && !model.isDisposed() && model.getValue() !== value) {
      if (readOnly) {
        model.setValue(value);
      } else {
        ed.pushUndoStop();
        ed.executeEdits('sync-value', [{ range: model.getFullModelRange(), text: value }]);
        ed.pushUndoStop();
      }
    }
  }, [value, readOnly]);

  return (
    <div
      ref={containerRef}
      style={{ height }}
      className="w-full overflow-hidden rounded-lg border border-slate-800 bg-slate-950"
    />
  );
}

export default MonacoComposeIDE;
