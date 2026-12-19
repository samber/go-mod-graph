import { useState, useMemo, useEffect, useRef } from 'react';
import ReactFlow, {
  Background,
  Controls,
  MiniMap,
  MarkerType,
} from 'reactflow';
import type { EdgeMarker } from 'reactflow';
import 'reactflow/dist/style.css';
import { STORAGE_KEYS } from './services/types';
import {
  NavActions,
  SettingsPanel,
  SearchForm,
  CustomNode,
  FocusOnTopNode,
  EmptyState,
  GraphStats,
  Loader,
} from './components';
import { useModuleGraph } from './hooks';
import { useModuleInput } from './hooks/useModuleInput';
import { useDarkMode } from './hooks/useDarkMode';
import { indexablePagePath } from './services/indexablePage';
import { setHasGraph } from './services/chrome';
import { usePostHog } from '@posthog/react';
import './App.css';

// Custom node type (module-level so the object identity is stable)
const nodeTypes = {
  custom: CustomNode,
};

function App() {
  const posthog = usePostHog();
  // Dark mode hook
  const { isDark, toggleDarkMode } = useDarkMode();
  // Settings state using localStorage hooks
  const [proxyUrl, setProxyUrl] = useState(() => {
    return localStorage.getItem(STORAGE_KEYS.PROXY_URL) || 'https://proxy.golang.org';
  });
  const [includeWeights, setIncludeWeights] = useState(() => {
    return localStorage.getItem(STORAGE_KEYS.INCLUDE_WEIGHTS) === 'true';
  });
  const [showSettings, setShowSettings] = useState(false);

  // Module input hook
  const { moduleInput, setModuleInput, parseModuleInput } = useModuleInput();

  // Release selector state: always mirrors the release suffix of the module input
  const selectedRelease = parseModuleInput(moduleInput).release;

  // Graph management hook
  const {
    nodes,
    edges,
    onNodesChange,
    onEdgesChange,
    releases,
    loading,
    error,
    loadGraph,
    loadVersions,
  } = useModuleGraph({ proxyUrl, includeWeights });

  const [hoveredEdgeId, setHoveredEdgeId] = useState<string | null>(null);
  const focusOnTopNodeRef = useRef(false);
  const hasReadUrlParamsRef = useRef(false);

  // Save includeWeights to localStorage whenever it changes
  useEffect(() => {
    localStorage.setItem(STORAGE_KEYS.INCLUDE_WEIGHTS, String(includeWeights));
  }, [includeWeights]);

  // Save proxyUrl to localStorage whenever it changes
  useEffect(() => {
    localStorage.setItem(STORAGE_KEYS.PROXY_URL, proxyUrl);
  }, [proxyUrl]);

  // Read URL parameters on mount
  useEffect(() => {
    if (hasReadUrlParamsRef.current) return;
    hasReadUrlParamsRef.current = true;

    const params = new URLSearchParams(window.location.search);
    const modParam = params.get('mod');
    const versionParam = params.get('version');

    if (modParam) {
      const combinedInput = versionParam ? `${modParam}@${versionParam}` : modParam;
      setModuleInput(combinedInput);
      // "?mod=path" (the navbar search form of the server-rendered pages) loads the latest release.
      loadGraph(combinedInput, versionParam);
    }
  }, [loadGraph, setModuleInput]); // Guarded by ref: runs once on mount

  // Sync URL with state changes (without adding to history)
  useEffect(() => {
    const { path, release } = parseModuleInput(moduleInput);
    const newUrl = path
      ? `?mod=${path}${release ? `&version=${release}` : ''}`
      : window.location.pathname;
    window.history.replaceState({}, '', newUrl);
  }, [moduleInput, selectedRelease, parseModuleInput]);

  // Load versions when module path changes (without version)
  useEffect(() => {
    const { path, release } = parseModuleInput(moduleInput);
    if (path && !release && path.includes('.')) {
      const timeoutId = setTimeout(() => {
        loadVersions(path);
      }, 2000); // Debounce (2 seconds)
      return () => clearTimeout(timeoutId);
    }
  }, [moduleInput, parseModuleInput, loadVersions]);

  // The static footer hides while a graph fills the page.
  useEffect(() => {
    setHasGraph(document.body, nodes.length > 0);
  }, [nodes.length]);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const { path, release } = parseModuleInput(moduleInput);
    posthog?.capture('module_analyzed', {
      module_path: path,
      release: release || selectedRelease || 'latest',
    });
    loadGraph(moduleInput, selectedRelease);
  };

  const handleExampleClick = (modulePath: string) => {
    posthog?.capture('example_clicked', { module_path: modulePath });
    setModuleInput(modulePath);
    // Load the graph immediately with the provided path
    loadGraph(modulePath, null);
  };

  const handleReleaseSelect = (release: string) => {
    const { path } = parseModuleInput(moduleInput);
    posthog?.capture('release_selected', {
      module_path: path,
      release,
    });
    // Update the input to include the version
    if (path && path.includes('.')) {
      const updatedInput = `${path}@${release}`;
      setModuleInput(updatedInput);
      // Load the graph with the new release
      loadGraph(updatedInput, release);
    }
  };

  const handleReleaseClear = () => {
    // Remove the version from the input
    const { path } = parseModuleInput(moduleInput);
    if (path) {
      setModuleInput(path);
    }
  };

  // Server-rendered page of the loaded module: the hub, or the version page when a release is selected.
  const indexableUrl = useMemo(() => {
    const { path, release } = parseModuleInput(moduleInput);
    return path ? indexablePagePath(path, release) : undefined;
  }, [moduleInput, parseModuleInput]);

  // Calculate total size from nodes
  const totalSize = useMemo(() => {
    return nodes.reduce((sum, node) => {
      const size = node.data.size;
      return sum + (typeof size === 'number' ? size : 0);
    }, 0);
  }, [nodes]);

  // Update edges with hover styles
  const edgesWithHover = useMemo(() => {
    return edges.map((edge) => {
      const isHovered = hoveredEdgeId === edge.id;
      const baseStyle = typeof edge.style === 'object' && edge.style !== null ? edge.style : {};
      const baseMarkerEnd = edge.markerEnd && typeof edge.markerEnd === 'object'
        ? edge.markerEnd
        : { type: MarkerType.ArrowClosed, width: 20, height: 20, color: '#57534e' };
      return {
        ...edge,
        style: {
          ...baseStyle,
          stroke: isHovered ? '#1e40af' : '#57534e',
          strokeWidth: isHovered ? 4 : 2.5,
          opacity: isHovered ? 1 : 0.8,
        },
        markerEnd: {
          ...baseMarkerEnd,
          color: isHovered ? '#1e40af' : '#57534e',
        } satisfies EdgeMarker,
      };
    });
  }, [edges, hoveredEdgeId]);

  return (
    <div className="app">
      {/* Theme and settings controls live in the static navbar (portal into #nav-actions) */}
      <NavActions
        onSettingsToggle={() => {
          if (!showSettings) posthog?.capture('settings_opened');
          setShowSettings(!showSettings);
        }}
        isDarkMode={isDark}
        onDarkModeToggle={toggleDarkMode}
      />

      {/* Settings Panel */}
      {showSettings && (
        <SettingsPanel
          proxyUrl={proxyUrl}
          onProxyUrlChange={setProxyUrl}
          onClose={() => setShowSettings(false)}
          includeWeights={includeWeights}
          onIncludeWeightsChange={setIncludeWeights}
        />
      )}

      {/* Search */}
      <div className="search">
        <div className="max-w">
          <form onSubmit={handleSubmit} className="search-form">
            <SearchForm
              moduleInput={moduleInput}
              onModuleInputChange={setModuleInput}
              releases={releases}
              selectedRelease={selectedRelease}
              onReleaseSelect={handleReleaseSelect}
              onReleaseClear={handleReleaseClear}
              loading={loading}
              onExampleClick={handleExampleClick}
              nodeCount={nodes.length}
              totalSize={totalSize}
              includeWeights={includeWeights}
            />
          </form>

          {/* Error */}
          {error && <div className="error">{error}</div>}
        </div>
      </div>

      {/* Graph */}
      <div className="graph-container">
        {loading && nodes.length === 0 ? (
          <div className="loading-state">
            <Loader className="loading-spinner-large" />
            <p className="loading-state-text">Loading dependency graph...</p>
          </div>
        ) : nodes.length === 0 ? (
          <EmptyState onExampleClick={handleExampleClick} />
        ) : (
          <>
            <ReactFlow
              nodes={nodes}
              edges={edgesWithHover}
              onNodesChange={onNodesChange}
              onEdgesChange={onEdgesChange}
              onEdgeMouseEnter={(_, edge) => setHoveredEdgeId(edge.id)}
              onEdgeMouseLeave={() => setHoveredEdgeId(null)}
              nodeTypes={nodeTypes}
              nodesDraggable={false}
              nodesConnectable={false}
              zoomOnScroll={true}
              panOnScroll={false}
              defaultEdgeOptions={{
                type: 'bezier',
                style: { stroke: '#57534e', strokeWidth: 2.5, opacity: 0.8 },
                markerEnd: { type: MarkerType.ArrowClosed, width: 20, height: 20, color: '#57534e' },
              }}
              style={{ backgroundColor: 'var(--color-bg)' }}
            >
              <Background color="var(--color-border)" gap={16} />
              <Controls />
              <MiniMap
                nodeColor={() => 'var(--color-bg-secondary)'}
                maskColor="rgba(0, 0, 0, 0.1)"
                style={{ backgroundColor: 'var(--color-bg-secondary)', border: '1px solid var(--color-border)' }}
              />
              <FocusOnTopNode nodes={nodes} hasFocusedRef={focusOnTopNodeRef} />
            </ReactFlow>
            <GraphStats
              nodeCount={nodes.length}
              edgeCount={edges.length}
              totalSize={includeWeights ? totalSize : undefined}
              pageUrl={indexableUrl}
            />
          </>
        )}
      </div>
    </div>
  );
}

export default App;
