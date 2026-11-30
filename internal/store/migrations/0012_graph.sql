CREATE TABLE graph_nodes (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  project TEXT NOT NULL,
  kind TEXT NOT NULL,
  path TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  sub TEXT NOT NULL DEFAULT '',
  lang TEXT NOT NULL DEFAULT '',
  hash TEXT NOT NULL DEFAULT '',
  line INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0,
  UNIQUE(project, kind, path, name)
);
CREATE INDEX graph_nodes_path ON graph_nodes(project, path);
CREATE TABLE graph_edges (
  src INTEGER NOT NULL,
  dst INTEGER NOT NULL,
  kind TEXT NOT NULL,
  PRIMARY KEY (src, dst, kind)
);
CREATE INDEX graph_edges_dst ON graph_edges(dst, kind);
CREATE TABLE memory_nodes (
  memory_id TEXT NOT NULL,
  node_id INTEGER NOT NULL,
  kind TEXT NOT NULL,
  PRIMARY KEY (memory_id, node_id, kind)
);
CREATE INDEX memory_nodes_node ON memory_nodes(node_id);
CREATE TABLE memory_links (
  src TEXT NOT NULL,
  dst TEXT NOT NULL,
  kind TEXT NOT NULL,
  PRIMARY KEY (src, dst, kind)
);
CREATE INDEX memory_links_dst ON memory_links(dst);
CREATE TRIGGER memories_del_graph AFTER DELETE ON memories BEGIN
  DELETE FROM memory_nodes WHERE memory_id = OLD.id;
  DELETE FROM memory_links WHERE src = OLD.id OR dst = OLD.id;
END;
INSERT OR IGNORE INTO memory_links(src, dst, kind) SELECT superseded_by, id, 'supersedes' FROM memories WHERE superseded_by IS NOT NULL;
CREATE TRIGGER memories_sup_ins AFTER INSERT ON memories WHEN NEW.superseded_by IS NOT NULL BEGIN
  INSERT OR IGNORE INTO memory_links(src, dst, kind) VALUES (NEW.superseded_by, NEW.id, 'supersedes');
END;
CREATE TRIGGER memories_sup_upd AFTER UPDATE OF superseded_by ON memories BEGIN
  DELETE FROM memory_links WHERE dst = OLD.id AND kind = 'supersedes';
  INSERT OR IGNORE INTO memory_links(src, dst, kind) SELECT NEW.superseded_by, NEW.id, 'supersedes' WHERE NEW.superseded_by IS NOT NULL;
END;
