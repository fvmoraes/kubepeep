# Decisões arquiteturais

Os ADRs registram decisões no contexto da sua adoção. A arquitetura atual é
descrita em [architecture.md](../architecture/overview.md); o suporte desktop posterior
é detalhado em [desktop-architecture.md](../architecture/desktop.md).

| ADR | Decisão |
| --- | --- |
| [0001](0001-cli-service-bootstrap.md) | CLI, bootstrap e composição Ginger |
| [0002](0002-health-and-degraded-state.md) | Prontidão local separada de estado externo degradado |
| [0003](0003-streaming-protocols.md) | Transportes SSE e exec WebSocket |
| [0004](0004-local-runtime-and-process-lifecycle.md) | Instância local, identidade e controle de lifecycle web |
| [0005](0005-design-system-resource-framework.md) | Design system e componentes de recursos |
| [0006](0006-cluster-scoped-resource-contract.md) | Contrato de recursos cluster-scoped |
| [0007](0007-discovery-catalog-and-delete-policy.md) | Catálogo de descoberta central e política de exclusão |

Preservar decisões históricas e registrar mudanças de decisão em novo ADR
numerado. Correções editoriais e relocação de links não alteram a decisão.
Relatos e transcripts de validação não pertencem ao texto normativo.
