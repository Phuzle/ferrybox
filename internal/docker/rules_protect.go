package docker

import "strings"

// dataImages are words in the name of an image that keeps data: databases,
// stores, queues and search engines. What is wrongly in it only means that a
// rule leaves one more container alone.
var dataImages = wordSet(`postgres postgresql postgis timescaledb pgvector pgautoupgrade mysql mariadb percona galera mongo mongodb
	redis valkey keydb dragonfly garnet clickhouse minio seaweedfs elasticsearch opensearch meilisearch typesense solr rabbitmq kafka redpanda
	nats pulsar activemq zookeeper etcd consul vault cassandra scylla scylladb couchdb couchbase cockroach cockroachdb neo4j memgraph dgraph
	arangodb surrealdb rethinkdb influxdb questdb victoriametrics mssql azuresqledge oracle db2 firebird yugabyte tidb qdrant weaviate milvus chroma
	chromadb postgrespro oriole immudb ferretdb`)

// toolImages are words of what only works with such a one: it can stop.
var toolImages = wordSet(`exporter express insight redisinsight admin pgadmin phpmyadmin ui web console commander client cli backup operator proxy mc dashboard manager init migrate`)

func wordSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(s) {
		out[w] = true
	}
	return out
}

// keepsData says whether an image is one of a known database or store, by its
// name: "docker.io/library/postgres:17", "clickhouse/clickhouse-server".
func keepsData(image string) bool {
	image, _, _ = strings.Cut(strings.ToLower(image), "@")
	parts := strings.Split(image, "/")
	last := len(parts) - 1
	parts[last], _, _ = strings.Cut(parts[last], ":")
	if last > 0 && strings.ContainsAny(parts[0], ".:") {
		parts, last = parts[1:], last-1 // the registry
	}
	words := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '_' || r == '.' })
	}
	for _, w := range words(parts[last]) {
		if toolImages[w] {
			return false
		}
	}
	for _, w := range words(parts[last]) {
		if dataImages[w] {
			return true
		}
	}
	// mssql/server: whose it is says it.
	return last > 0 && parts[last] == "server" && dataImages[parts[last-1]]
}

// protects says whether rules leave c alone: what the user said, by its name,
// or else whether it is a database. A test's database is not kept.
func (s *Service) protects(c *Container) bool {
	if on, said := s.kept[c.Name]; said {
		return on
	}
	return !c.Temporary && keepsData(c.Image)
}

// keepBoxes takes what the user said about protection, by container name.
func (s *Service) keepBoxes(said map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kept = said
}

// protect notes what the user says about the container name.
func (s *Service) protect(name string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.kept == nil {
		s.kept = map[string]bool{}
	}
	s.kept[name] = on
}

// protected says whether rules leave the container name alone now.
func (s *Service) protected(name string) bool {
	d, err := s.find(name)
	return err == nil && d.Protected
}

// keeps is protects for a container that the engine may not have seen yet.
func (s *Service) keeps(name, image string, labels map[string]string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.protects(&Container{Name: name, Image: image, Temporary: isTemporary(labels)})
}

// listed says whether the containers were read at least once.
func (s *Service) listed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.listAt.IsZero()
}
