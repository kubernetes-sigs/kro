---
sidebar_position: 1
sidebar_label: SimpleSchema
---

# Simple Schema

**kro** follows a different approach for defining your API schema and shapes. It
uses a human-friendly and readable syntax that is OpenAPI specification
compatible. Here's an example:

```kro
apiVersion: kro.run/v1alpha1
kind: ResourceGraphDefinition
metadata:
  name: web-application
spec:
  schema:
    apiVersion: v1alpha1
    kind: WebApplication
    scope: Namespaced  # or "Cluster" for cluster-scoped instances
    spec:
      # Basic types
      name: string | required=true immutable=true description="My Name"
      replicas: integer | default=1 minimum=1 maximum=100
      image: string | required=true

      # Unstructured objects
      values: object | required=true

      # Structured type
      ingress:
        enabled: boolean | default=false
        host: string | default="example.com"
        path: string | default="/"

      # Array type
      ports: "[]integer"

      # Map type
      env: "map[string]myType"

    # Custom Types
    types:
      myType:
        value1: string | required=true
        value2: integer | default=42

    status:
      # Status fields with auto-inferred types
      availableReplicas: ${deployment.status.availableReplicas}
      serviceEndpoint: ${service.status.loadBalancer.ingress[0].hostname}

  # resources: the deployment and service the status fields read from
  # (omitted here; see the ResourceGraphDefinition docs)
```

## Type Definitions

### Basic Types

kro supports these foundational types:

- `string`: Text values
- `integer`: Whole numbers
- `boolean`: True/False values
- `float`: Decimal numbers

For example:

```simpleschema
name: string
age: integer
enabled: boolean
price: float
```

### Structure Types

You can create complex objects by nesting fields. Each field can use any type,
including other structures:

```simpleschema
# Simple structure
address:
  street: string
  city: string
  zipcode: string

# Nested structures
user:
  name: string
  address: # Nested object
    street: string
    city: string
  contacts: "[]string" # Array of strings
```

### Unstructured Objects

Unstructured objects are declared using `object` as a type.

:::warning

This disables the field-validation normally offered by kro, and forwards the values to your RGD as-is. This is generally discouraged and should therefore be used with caution. In most cases, using a structured object is a better approach.

:::

```kro
kind: ResourceGraphDefintion
metadata: {}
spec:
  schema:
    spec:
      additionalHelmChartValues: object
```

This allows you to pass data to your CRDs directly in cases where the schema is not known in advance. This type supports any valid object, and can mix and match different primitives as well as structured types.

```yaml
apiVersion: kro.run/v1alpha1
kind: CRDWithUnstructuredObjects
metadata:
  name: test-instance
spec:
  additionalHelmChartValues:
    boolean-value: true
    numeric-value: 42
    structural-type:
      with-additional:
        nested: fields
    string-value: my-string
    mapping-value:
      - item1
      - item2
      - item3
```

### Array Types

Arrays are denoted using `[]` syntax:

- Basic arrays: `[]string`, `[]integer`, `[]boolean`

Examples:

```simpleschema
tags: []string
ports: []integer
```

### Map Types

Maps are key-value pairs denoted as `map[keyType]valueType`:

- `map[string]string`: String to string mapping
- `map[string]integer`: String to integer mapping

Examples:

```simpleschema
labels: "map[string]string"
metrics: "map[string]float"
```

### Nested Arrays and Maps

Arrays and maps can be nested to create more complex data structures:

| Pattern             | Description     | Example                          |
| ------------------- | --------------- | -------------------------------- |
| `[][]Type`          | Array of arrays | `matrix: "[][]integer"`          |
| `map[string][]Type` | Map of arrays   | `tags: "map[string][]string"`    |
| `[]map[string]Type` | Array of maps   | `configs: "[]map[string]string"` |

### Custom Types

Custom types are specified in the separate `types` section.
They provide a map of names to type specifications that follow the simple schema.

Example:

```simpleschema
schema:
  types:
    Person:
      name: string
      age: integer
  spec:
    people: '[]Person | required=true'
```

#### Recursive Type References

Custom types can reference other custom types. kro automatically resolves dependencies using topological sorting:

```simpleschema
schema:
  types:
    Address:
      street: string
      city: string
    Company:
      name: string
      headquarters: Address
    Employee:
      name: string
      company: Company
  spec:
    ceo: Employee
```

kro processes types in dependency order (Address → Company → Employee) and expands them inline in the generated CRD.

#### Cyclic Dependency Detection

kro detects and rejects cyclic dependencies between custom types:

```simpleschema
# This will fail validation
schema:
  types:
    Person:
      name: string
      employer: Company
    Company:
      name: string
      employees: "[]Person"  # Creates cycle: Person → Company → Person
```

To resolve cycles, restructure types to break the circular reference or use inline object definitions.

## Validation and Documentation

Fields can have multiple markers for validation and documentation:

```simpleschema
name: string | required=true default="app" description="Application name"
replicas: integer | default=3 minimum=1 maximum=10
mode: string | enum="debug,info,warn,error" default="info"
```

### Supported Markers

- `required=true`: Field must be provided
- `default=value`: Default value if not specified
- `description="..."`: Field documentation
- `enum="value1,value2"`: Allowed values
- `minimum=value`: Minimum value for numbers
- `maximum=value`: Maximum value for numbers
- `immutable=true`: Field cannot be changed after creation
- `pattern="regex"`: Regular expression pattern for string validation
- `minLength=number`: Minimum length for strings
- `maxLength=number`: Maximum length for strings
- `uniqueItems=true`: Ensures array elements are unique
- `minItems=number`: Minimum number of items in arrays
- `maxItems=number`: Maximum number of items in arrays
- `listType=atomic|set|map`: Specifies how Kubernetes should treat the array for merge operations
- `listMapKey=fieldName`: Specifies which field(s) to use as keys when `listType=map` (can be repeated for composite keys)
- `validation="<CEL rule>"`: A [CEL validation rule](https://kubernetes.io/docs/reference/using-api/cel/) evaluated by the API server against the field's value, available as `self`. For example `validation="self <= 10 || self % 2 == 0"`
- `selectable=true`: Publish the field on the generated CRD as a [selectable field](https://kubernetes.io/docs/tasks/extend-kubernetes/custom-resources/custom-resource-definitions/#field-selectors). See [Selectable fields](#selectable-fields).

Markers follow the type after a single `|` and are separated by spaces, as in the examples above.

### Selectable fields

`selectable=true` copies the field into `spec.versions[].selectableFields` on the generated CRD, so instances can be filtered on the API server:

```bash
kubectl get applications --field-selector spec.environment=prod
```

```simpleschema
environment: string | default="dev" selectable=true
region: string | required=true selectable=true
replicas: integer | default=1
```

Kubernetes accepts only string, integer, and boolean fields, including enums of those types. The JSON path has to point at a scalar, so the marker is rejected on numbers, objects, and arrays, and on any field nested inside an array or a map. An RGD may mark at most 6 selectable fields. Kubernetes allows 8 per CRD version; kro reserves the other two so it can later mark `status.state` selectable without breaking existing schemas. `selectable=false` does not publish the field. On a type alias, `selectable=true` applies everywhere that alias is used unless the use site sets `selectable=false`.

The marker is read from the instance spec and from custom types that spec uses. Status fields are CEL expressions, so they cannot be marked.

### String Validation Markers

String fields support additional validation markers:

- **`pattern="regex"`**: Validates the string against a regular expression pattern
- **`minLength=number`**: Sets the minimum number of characters
- **`maxLength=number`**: Sets the maximum number of characters

Examples:

```simpleschema
# Email validation
email: string | pattern="^[\\w\\.-]+@[\\w\\.-]+\\.\\w+$" required=true

# Username with length constraints and pattern
username: string | minLength=3 maxLength=15 pattern="^[a-zA-Z0-9_]+$"

# Country code format
countryCode: string | pattern="^[A-Z]{2}$" minLength=2 maxLength=2

# Password with minimum length
password: string | minLength=8 description="Password must be at least 8 characters"
```

### Array Validation Markers

Array fields support validation markers to ensure data quality:

- **`uniqueItems=true`**: Ensures all elements in the array are unique
- **`uniqueItems=false`**: Allows duplicate elements (default behavior)
- **`minItems=number`**: Sets the minimum number of elements required in the array
- **`maxItems=number`**: Sets the maximum number of elements allowed in the array
- **`listType=atomic|set|map`**: Controls how Kubernetes handles array merges (atomic=replace all, set=merge unique values, map=merge by key)
- **`listMapKey=fieldName`**: Specifies key field(s) when `listType=map` (must be required or have default value). Can be repeated for composite keys.

Examples:

```simpleschema
# Unique tags with size constraints
tags: '[]string | uniqueItems=true minItems=1 maxItems=10 description="1-10 unique tags"'

# Unique port numbers with minimum requirement
ports: '[]integer | uniqueItems=true minItems=1 description="At least one unique port"'

# Allow duplicate comments with size limits
comments: '[]string | uniqueItems=false maxItems=50 description="Up to 50 comments"'

# Complex validation with multiple markers
roles: '[]string | uniqueItems=true minItems=1 maxItems=5 required=true description="1-5 unique user roles"'

# Optional array with size constraints
priorities: '[]integer | minItems=0 maxItems=3 description="Up to 3 priority levels"'

# Array with map-based merging using custom type
types:
  Container:
    name: string | required=true
    port: integer | required=true
spec:
  containers: '[]Container | listType=map listMapKey=name listMapKey=port'
```

For example:

```simpleschema
name: string | required=true default="app" description="Application name"
id: string | required=true immutable=true description="Unique identifier"
replicas: integer | default=3 minimum=1 maximum=10
price: float | minimum=0.01 maximum=999.99
mode: string | enum="debug,info,warn,error" default="info"
email: string | pattern="^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$" description="Valid email address"
username: string | minLength=3 maxLength=20 pattern="^[a-zA-Z0-9_]+$"
tags: '[]string | uniqueItems=true minItems=1 maxItems=10 description="1-10 unique tags"'
```

:::warning Floating Point Precision
When using `float` or `double` types in CEL expressions (particularly in `readyWhen` or `includeWhen` conditions), be aware of floating point precision issues that could cause unexpected behavior. Avoid comparing floating point values for equality in conditional logic. Prefer using `string`, `integer`, or `boolean` types whenever possible to avoid precision-related oscillations in resource state.
:::

## Status Fields

Status fields use CEL expressions to reference values from resources. kro
automatically:

- Infers the correct types from the expressions
- Validates that referenced resources exist at ResourceGraphDefinition creation time
- Updates values when the underlying resources change
- Validates type compatibility using CEL's native type system

```kro
status:
  # Types are inferred from the referenced fields
  availableReplicas: ${deployment.status.availableReplicas}  # integer
  endpoint: ${service.status.loadBalancer.ingress[0].hostname}  # string
  metadata: ${deployment.metadata}  # object
```

### Single vs Multi-Expression Fields

Status fields can contain either a single CEL expression or multiple expressions concatenated together:

**Single Expression Fields** can be any type:
```kro
status:
  replicas: ${deployment.status.replicas}  # integer
  metadata: ${deployment.metadata}  # object
  name: ${deployment.metadata.name}  # string
  ready: ${deployment.status.conditions.exists(c, c.type == 'Available')}  # boolean
```

**Multi-Expression Fields** (string templating) must contain only string expressions:
```kro
status:
  # ✓ Valid - all expressions return strings
  endpoint: "https://${service.metadata.name}.${service.metadata.namespace}.svc.cluster.local"

  # ✓ Valid - explicit string conversion
  summary: "Replicas: ${string(deployment.status.replicas)}, Ready: ${string(deployment.status.ready)}"

  # ✗ Invalid - concatenating non-string types
  invalid: "${deployment.status.replicas}-${deployment.metadata}"  # Will fail validation
```

Multi-expression fields are useful for string templating scenarios like constructing URLs, connection strings, or IAM policies:

```kro
status:
  iamPolicy: |
    {
      "Effect": "Allow",
      "Resource": "arn:aws:s3:::${bucket.metadata.name}/*",
      "Principal": "${serviceAccount.metadata.name}"
    }
```

:::tip
Use explicit `string()` conversions when concatenating non-string values to ensure type compatibility.

Alternatively, you can use CEL's built-in `format()` function for string formatting:
```kro
status:
  endpoint: ${"https://%s.%s.svc.cluster.local".format([service.metadata.name, service.metadata.namespace])}
```

The `${...}${...}` templating syntax is a kro convenience feature that makes common string concatenation patterns more readable.
:::

## Default Status Fields

kro automatically injects two fields to every instance's status:

### 1. Conditions

An array of condition objects tracking the instance's state:

```kro
status:
  conditions:
    - type: string # e.g., "Ready", "InstanceManaged", "GraphResolved", "ResourcesReady"
      status: string # "True", "False", "Unknown"
      lastTransitionTime: string
      observedGeneration: integer
      reason: string
      message: string
```

kro provides a hierarchical condition structure:

- `Ready`: Top-level condition indicating the instance is fully operational
  - `InstanceManaged`: Instance finalizers and labels are properly set
  - `GraphResolved`: Runtime graph has been created and resources resolved
  - `ResourcesReady`: All resources in the graph are created and ready

The `Ready` condition aggregates the state of all sub-conditions and only becomes `True` when all sub-conditions are `True`. Each condition includes an `observedGeneration` field that tracks which generation of the instance the condition reflects.

### 2. State

A high-level summary of the instance's status:

```kro
status:
  state: string # ACTIVE, IN_PROGRESS, FAILED, DELETING, ERROR
```

:::tip

`conditions` and `state` are reserved words. If defined in your schema, kro will
override them with its own values.

:::

## Additional Printer Columns

You can define `additionalPrinterColumns` for the created CRD through the ResourceGraphDefinition by setting them on `spec.schema.additionalPrinterColumns`.

```kro
schema:
  spec:
    image: string | default="nginx"
  status:
    availableReplicas: ${deployment.status.availableReplicas}
  additionalPrinterColumns:
    - jsonPath: .status.availableReplicas
      name: Available replicas
      type: integer
    - jsonPath: .spec.image
      name: Image
      type: string
```
