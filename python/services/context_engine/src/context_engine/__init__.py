"""Context engine: the intelligence layer of Remote Orchestrator.

Planned responsibilities: context compilation, retrieval, semantic
checkpoint processing, belief extraction, conflict analysis, context
compression, and LLM-assisted structured transformations.

Boundary (ADR 0002): the context engine *proposes*. It reads project state
from the control plane API and submits results back to it. It holds no
database credentials and never writes authoritative state itself.
"""

__version__ = "0.0.0"
