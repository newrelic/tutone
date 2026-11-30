//go:build unit
// +build unit

package schema

import (
	"sort"
	"strings"
	"testing"

	"github.com/newrelic/tutone/internal/config"
	log "github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMutationInMutations(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		Name           string
		Mutations      []config.MutationConfig
		ExpectedResult bool
	}{
		"simple string": {
			Name: "asdf",
			Mutations: []config.MutationConfig{
				{
					Name: "asdf",
				},
			},
			ExpectedResult: true,
		},
		"no match": {
			Name: "bar",
			Mutations: []config.MutationConfig{
				{
					Name: "foo",
				},
			},
			ExpectedResult: false,
		},
		"regexp match simple": {
			Name: "edgeCreateTraceFilterRules",
			Mutations: []config.MutationConfig{
				{
					Name: "edge.*",
				},
			},
			ExpectedResult: true,
		},
		"regexp match complex": {
			Name: "edgeCreateTraceFilterRules",
			Mutations: []config.MutationConfig{
				{
					Name: "edge(Create|Delete)TraceFilterRules",
				},
			},
			ExpectedResult: true,
		},
		"regexp no match": {
			Name: "bar",
			Mutations: []config.MutationConfig{
				{
					Name: "/foo(Create|Delete)/",
				},
			},
			ExpectedResult: false,
		},
	}

	for caseName, tc := range cases {
		result := mutationNameInMutations(tc.Name, tc.Mutations)
		assert.Equal(t, tc.ExpectedResult, result, caseName)
	}
}

func TestExpandTypes(t *testing.T) {
	t.Parallel()

	// schema cached by 'make test-prep'
	s, err := Load("../../testdata/schema.json")
	assert.NoError(t, err)

	cases := map[string]struct {
		Types         []config.TypeConfig
		Mutations     []config.MutationConfig
		ExpectErr     bool
		ExpectReason  string
		ExpectedNames []string
	}{
		"single type": {
			Types: []config.TypeConfig{{
				Name: "AlertsPolicy",
			}},
			Mutations:     []config.MutationConfig{},
			ExpectedNames: []string{"AlertsIncidentPreference", "AlertsPolicy", "EntityGuid", "ID", "Int", "String"},
		},
		"single mutation": {
			Types: []config.TypeConfig{},
			Mutations: []config.MutationConfig{{
				Name: "alertsNrqlConditionBaselineCreate",
			}},
			ExpectedNames: []string{"AccountOutline", "AccountReference", "AlertableEntityOutline", "AlertsFillOption", "AlertsNrqlBaselineCondition", "AlertsNrqlBaselineDirection", "AlertsNrqlCondition", "AlertsNrqlConditionBaselineInput", "AlertsNrqlConditionExpiration", "AlertsNrqlConditionExpirationInput", "AlertsNrqlConditionPrediction", "AlertsNrqlConditionPriority", "AlertsNrqlConditionQuery", "AlertsNrqlConditionQueryInput", "AlertsNrqlConditionSignal", "AlertsNrqlConditionSignalInput", "AlertsNrqlConditionTerms", "AlertsNrqlConditionTermsOperator", "AlertsNrqlConditionTermsWithPrediction", "AlertsNrqlConditionThresholdOccurrences", "AlertsNrqlConditionType", "AlertsNrqlDynamicConditionTermsInput", "AlertsNrqlDynamicConditionTermsOperator", "AlertsNrqlOutlierCondition", "AlertsNrqlSignalSeasonality", "AlertsNrqlStaticCondition", "AlertsNrqlStaticConditionValueFunction", "AlertsNrqlTerms", "AlertsOutlierConfiguration", "AlertsOutlierDbScanConfiguration", "AlertsSignalAggregationMethod", "AlertsViolationTimeLimit", "ApmApplicationEntityOutline", "ApmApplicationRunningAgentVersions", "ApmApplicationSettings", "ApmApplicationSummaryData", "ApmBrowserApplicationEntityOutline", "ApmBrowserApplicationSummaryData", "ApmDatabaseInstanceEntityOutline", "ApmExternalServiceEntityOutline", "ApmExternalServiceSummaryData", "Boolean", "BrowserAgentInstallType", "BrowserApplicationEntityOutline", "BrowserApplicationRunningAgentVersions", "BrowserApplicationSettings", "BrowserApplicationSummaryData", "DashboardEntityOutline", "DashboardEntityOwnerInfo", "DashboardEntityOwnerType", "DashboardEntityPermissions", "DateTime", "EntityAlertSeverity", "EntityGoldenContext", "EntityGoldenContextInput", "EntityGoldenContextScopedGoldenMetrics", "EntityGoldenContextScopedGoldenTags", "EntityGoldenEventObjectId", "EntityGoldenMetric", "EntityGoldenMetricDefinition", "EntityGoldenMetricUnit", "EntityGoldenNrqlTimeWindowInput", "EntityGoldenOriginalDefinitionWithSelector", "EntityGoldenOriginalQueryWithSelector", "EntityGoldenTag", "EntityGuid", "EntityOutline", "EntityTag", "EntityType", "EpochMilliseconds", "ExternalEntityOutline", "Float", "GenericEntityOutline", "GenericInfrastructureEntityOutline", "ID", "InfrastructureAwsLambdaFunctionEntityOutline", "InfrastructureHostEntityOutline", "InfrastructureHostSummaryData", "InfrastructureIntegrationEntityOutline", "Int", "KeyTransactionEntityOutline", "Minutes", "MobileAppSummaryData", "MobileApplicationEntityOutline", "Nrql", "Seconds", "SecureCredentialEntityOutline", "SecureCredentialSummaryData", "SemVer", "ServiceLevelActor", "ServiceLevelActorType", "ServiceLevelDefinition", "ServiceLevelEvents", "ServiceLevelEventsQuery", "ServiceLevelEventsQuerySelect", "ServiceLevelEventsQuerySelectFunction", "ServiceLevelIndicator", "ServiceLevelIndicatorResultQueries", "ServiceLevelMetadata", "ServiceLevelObjective", "ServiceLevelObjectiveResultQueries", "ServiceLevelObjectiveRollingTimeWindow", "ServiceLevelObjectiveRollingTimeWindowUnit", "ServiceLevelObjectiveTimeWindow", "ServiceLevelResultQuery", "ServiceLevelSystemIdentityActor", "ServiceLevelUserActor", "String", "SyntheticMonitorEntityOutline", "SyntheticMonitorStatus", "SyntheticMonitorSummaryData", "SyntheticMonitorType", "TeamEntityOutline", "ThirdPartyServiceEntityOutline", "TimeWindowInput", "UnavailableEntityOutline", "UserReference", "WorkloadEntityOutline", "WorkloadStatus", "WorkloadStatusSource", "WorkloadStatusValue"},
		},
		"sample interface type": {
			Types: []config.TypeConfig{{
				Name: "CloudProvider",
			}},
			Mutations:     []config.MutationConfig{},
			ExpectedNames: []string{"Boolean", "CloudAwsEuSovereignProvider", "CloudAwsGovCloudProvider", "CloudAwsProvider", "CloudBaseProvider", "CloudDashboardTemplate", "CloudGcpProvider", "CloudProvider", "CloudService", "CloudTemplateParam", "EpochSeconds", "Int", "String"},
		},
		"nested slice of interface": {
			Types: []config.TypeConfig{{
				Name: "CloudLinkedAccount",
			}},
			Mutations:     []config.MutationConfig{},
			ExpectedNames: []string{"Boolean", "CloudAlbIntegration", "CloudApigatewayIntegration", "CloudAutoscalingIntegration", "CloudAwsAppsyncIntegration", "CloudAwsAthenaIntegration", "CloudAwsAutoDiscoveryIntegration", "CloudAwsCognitoIntegration", "CloudAwsConnectIntegration", "CloudAwsDirectconnectIntegration", "CloudAwsDocdbIntegration", "CloudAwsEuSovereignProvider", "CloudAwsFsxIntegration", "CloudAwsGlueIntegration", "CloudAwsGovCloudProvider", "CloudAwsKinesisanalyticsIntegration", "CloudAwsMediaconvertIntegration", "CloudAwsMediapackagevodIntegration", "CloudAwsMetadataEuSovereignIntegration", "CloudAwsMetadataGovIntegration", "CloudAwsMetadataIntegration", "CloudAwsMqIntegration", "CloudAwsMsElasticacheEuSovereignIntegration", "CloudAwsMsElasticacheGovIntegration", "CloudAwsMsElasticacheIntegration", "CloudAwsMskIntegration", "CloudAwsNeptuneIntegration", "CloudAwsProvider", "CloudAwsQldbIntegration", "CloudAwsRoute53resolverIntegration", "CloudAwsStatesIntegration", "CloudAwsTagsGlobalEuSovereignIntegration", "CloudAwsTagsGlobalGovIntegration", "CloudAwsTagsGlobalIntegration", "CloudAwsTransitgatewayIntegration", "CloudAwsWafIntegration", "CloudAwsWafv2Integration", "CloudAwsXrayIntegration", "CloudAzureApimanagementIntegration", "CloudAzureAppgatewayIntegration", "CloudAzureAppserviceIntegration", "CloudAzureAutoDiscoveryIntegration", "CloudAzureContainersIntegration", "CloudAzureCosmosdbIntegration", "CloudAzureCostmanagementIntegration", "CloudAzureDatafactoryIntegration", "CloudAzureEventhubIntegration", "CloudAzureExpressrouteIntegration", "CloudAzureFirewallsIntegration", "CloudAzureFrontdoorIntegration", "CloudAzureFunctionsIntegration", "CloudAzureKeyvaultIntegration", "CloudAzureLoadbalancerIntegration", "CloudAzureLogicappsIntegration", "CloudAzureMachinelearningIntegration", "CloudAzureMariadbIntegration", "CloudAzureMonitorIntegration", "CloudAzureMysqlIntegration", "CloudAzureMysqlflexibleIntegration", "CloudAzurePostgresqlIntegration", "CloudAzurePostgresqlflexibleIntegration", "CloudAzurePowerbidedicatedIntegration", "CloudAzureRediscacheIntegration", "CloudAzureServicebusIntegration", "CloudAzureSqlIntegration", "CloudAzureSqlmanagedIntegration", "CloudAzureStorageIntegration", "CloudAzureVirtualmachineIntegration", "CloudAzureVirtualnetworksIntegration", "CloudAzureVmsIntegration", "CloudAzureVpngatewaysIntegration", "CloudBaseIntegration", "CloudBaseProvider", "CloudBillingIntegration", "CloudCciAwsS3Integration", "CloudCloudfrontIntegration", "CloudCloudtrailIntegration", "CloudConfluentKafkaConnectorResourceIntegration", "CloudConfluentKafkaFlinkResourceIntegration", "CloudConfluentKafkaKsqlResourceIntegration", "CloudConfluentKafkaResourceIntegration", "CloudDashboardTemplate", "CloudDynamodbIntegration", "CloudEbsIntegration", "CloudEc2Integration", "CloudEcsIntegration", "CloudEfsIntegration", "CloudElasticacheIntegration", "CloudElasticbeanstalkIntegration", "CloudElasticsearchIntegration", "CloudElbIntegration", "CloudEmrIntegration", "CloudFossaIssuesIntegration", "CloudGcpAiplatformIntegration", "CloudGcpAlloydbIntegration", "CloudGcpAppengineIntegration", "CloudGcpBigqueryIntegration", "CloudGcpBigtableIntegration", "CloudGcpComposerIntegration", "CloudGcpDataflowIntegration", "CloudGcpDataprocIntegration", "CloudGcpDatastoreIntegration", "CloudGcpFirebasedatabaseIntegration", "CloudGcpFirebasehostingIntegration", "CloudGcpFirebasestorageIntegration", "CloudGcpFirestoreIntegration", "CloudGcpFunctionsIntegration", "CloudGcpGenericIntegration", "CloudGcpInterconnectIntegration", "CloudGcpKubernetesIntegration", "CloudGcpLoadbalancingIntegration", "CloudGcpMemcacheIntegration", "CloudGcpProvider", "CloudGcpPubsubIntegration", "CloudGcpRedisIntegration", "CloudGcpRouterIntegration", "CloudGcpRunIntegration", "CloudGcpSpannerIntegration", "CloudGcpSqlIntegration", "CloudGcpStorageIntegration", "CloudGcpVmsIntegration", "CloudGcpVpcaccessIntegration", "CloudHealthIntegration", "CloudIamIntegration", "CloudIntegration", "CloudIotIntegration", "CloudKinesisFirehoseIntegration", "CloudKinesisIntegration", "CloudLambdaIntegration", "CloudLinkedAccount", "CloudMetricCollectionMode", "CloudOciLogsIntegration", "CloudOciMetadataAndTagsIntegration", "CloudProvider", "CloudRdsIntegration", "CloudRedshiftIntegration", "CloudRoute53Integration", "CloudS3Integration", "CloudSecurityHubIntegration", "CloudService", "CloudSesIntegration", "CloudSnsIntegration", "CloudSqsIntegration", "CloudTemplateParam", "CloudTrustedadvisorIntegration", "CloudVpcIntegration", "EpochSeconds", "Int", "String"},
		},
		"leveraging string replacer": {
			Types: []config.TypeConfig{},
			Mutations: []config.MutationConfig{{
				Name: "apiAccessCreateKeys",
			}},
			ExpectedNames: []string{"AccountReference", "ApiAccessCreateIngestKeyInput", "ApiAccessCreateInput", "ApiAccessCreateKeyResponse", "ApiAccessCreateUserKeyInput", "ApiAccessIngestKey", "ApiAccessIngestKeyError", "ApiAccessIngestKeyErrorType", "ApiAccessIngestKeyType", "ApiAccessKey", "ApiAccessKeyError", "ApiAccessKeyType", "ApiAccessUserKey", "ApiAccessUserKeyError", "ApiAccessUserKeyErrorType", "Boolean", "EpochSeconds", "ID", "Int", "String", "UserReference"},
		},
		"complicated cloud confirms complications": {
			Types: []config.TypeConfig{},
			Mutations: []config.MutationConfig{{
				Name: "cloudDisableIntegration",
			}},
			ExpectedNames: []string{"Boolean", "CloudAlbIntegration", "CloudApigatewayIntegration", "CloudAutoscalingIntegration", "CloudAwsAppsyncIntegration", "CloudAwsAthenaIntegration", "CloudAwsAutoDiscoveryIntegration", "CloudAwsCognitoIntegration", "CloudAwsConnectIntegration", "CloudAwsDirectconnectIntegration", "CloudAwsDisableIntegrationsInput", "CloudAwsDocdbIntegration", "CloudAwsEuSovereignDisableIntegrationsInput", "CloudAwsEuSovereignProvider", "CloudAwsFsxIntegration", "CloudAwsGlueIntegration", "CloudAwsGovCloudProvider", "CloudAwsGovcloudDisableIntegrationsInput", "CloudAwsKinesisanalyticsIntegration", "CloudAwsMediaconvertIntegration", "CloudAwsMediapackagevodIntegration", "CloudAwsMetadataEuSovereignIntegration", "CloudAwsMetadataGovIntegration", "CloudAwsMetadataIntegration", "CloudAwsMqIntegration", "CloudAwsMsElasticacheEuSovereignIntegration", "CloudAwsMsElasticacheGovIntegration", "CloudAwsMsElasticacheIntegration", "CloudAwsMskIntegration", "CloudAwsNeptuneIntegration", "CloudAwsProvider", "CloudAwsQldbIntegration", "CloudAwsRoute53resolverIntegration", "CloudAwsStatesIntegration", "CloudAwsTagsGlobalEuSovereignIntegration", "CloudAwsTagsGlobalGovIntegration", "CloudAwsTagsGlobalIntegration", "CloudAwsTransitgatewayIntegration", "CloudAwsWafIntegration", "CloudAwsWafv2Integration", "CloudAwsXrayIntegration", "CloudAzureApimanagementIntegration", "CloudAzureAppgatewayIntegration", "CloudAzureAppserviceIntegration", "CloudAzureAutoDiscoveryIntegration", "CloudAzureContainersIntegration", "CloudAzureCosmosdbIntegration", "CloudAzureCostmanagementIntegration", "CloudAzureDatafactoryIntegration", "CloudAzureDisableIntegrationsInput", "CloudAzureEventhubIntegration", "CloudAzureExpressrouteIntegration", "CloudAzureFirewallsIntegration", "CloudAzureFrontdoorIntegration", "CloudAzureFunctionsIntegration", "CloudAzureKeyvaultIntegration", "CloudAzureLoadbalancerIntegration", "CloudAzureLogicappsIntegration", "CloudAzureMachinelearningIntegration", "CloudAzureMariadbIntegration", "CloudAzureMonitorIntegration", "CloudAzureMysqlIntegration", "CloudAzureMysqlflexibleIntegration", "CloudAzurePostgresqlIntegration", "CloudAzurePostgresqlflexibleIntegration", "CloudAzurePowerbidedicatedIntegration", "CloudAzureRediscacheIntegration", "CloudAzureServicebusIntegration", "CloudAzureSqlIntegration", "CloudAzureSqlmanagedIntegration", "CloudAzureStorageIntegration", "CloudAzureVirtualmachineIntegration", "CloudAzureVirtualnetworksIntegration", "CloudAzureVmsIntegration", "CloudAzureVpngatewaysIntegration", "CloudBaseIntegration", "CloudBaseProvider", "CloudBillingIntegration", "CloudCciAwsDisableIntegrationsInput", "CloudCciAwsS3Integration", "CloudCloudfrontIntegration", "CloudCloudtrailIntegration", "CloudConfluentDisableIntegrationsInput", "CloudConfluentKafkaConnectorResourceIntegration", "CloudConfluentKafkaFlinkResourceIntegration", "CloudConfluentKafkaKsqlResourceIntegration", "CloudConfluentKafkaResourceIntegration", "CloudDashboardTemplate", "CloudDisableAccountIntegrationInput", "CloudDisableIntegrationPayload", "CloudDisableIntegrationsInput", "CloudDynamodbIntegration", "CloudEbsIntegration", "CloudEc2Integration", "CloudEcsIntegration", "CloudEfsIntegration", "CloudElasticacheIntegration", "CloudElasticbeanstalkIntegration", "CloudElasticsearchIntegration", "CloudElbIntegration", "CloudEmrIntegration", "CloudFossaDisableIntegrationsInput", "CloudFossaIssuesIntegration", "CloudGcpAiplatformIntegration", "CloudGcpAlloydbIntegration", "CloudGcpAppengineIntegration", "CloudGcpBigqueryIntegration", "CloudGcpBigtableIntegration", "CloudGcpComposerIntegration", "CloudGcpDataflowIntegration", "CloudGcpDataprocIntegration", "CloudGcpDatastoreIntegration", "CloudGcpDisableIntegrationsInput", "CloudGcpFirebasedatabaseIntegration", "CloudGcpFirebasehostingIntegration", "CloudGcpFirebasestorageIntegration", "CloudGcpFirestoreIntegration", "CloudGcpFunctionsIntegration", "CloudGcpGenericIntegration", "CloudGcpInterconnectIntegration", "CloudGcpKubernetesIntegration", "CloudGcpLoadbalancingIntegration", "CloudGcpMemcacheIntegration", "CloudGcpProvider", "CloudGcpPubsubIntegration", "CloudGcpRedisIntegration", "CloudGcpRouterIntegration", "CloudGcpRunIntegration", "CloudGcpSpannerIntegration", "CloudGcpSqlIntegration", "CloudGcpStorageIntegration", "CloudGcpVmsIntegration", "CloudGcpVpcaccessIntegration", "CloudHealthIntegration", "CloudIamIntegration", "CloudIntegration", "CloudIntegrationMutationError", "CloudIotIntegration", "CloudKinesisFirehoseIntegration", "CloudKinesisIntegration", "CloudLambdaIntegration", "CloudLinkedAccount", "CloudMetricCollectionMode", "CloudOciDisableIntegrationsInput", "CloudOciLogsIntegration", "CloudOciMetadataAndTagsIntegration", "CloudProvider", "CloudRdsIntegration", "CloudRedshiftIntegration", "CloudRoute53Integration", "CloudS3Integration", "CloudSecurityHubIntegration", "CloudService", "CloudSesIntegration", "CloudSnsIntegration", "CloudSqsIntegration", "CloudTemplateParam", "CloudTrustedadvisorIntegration", "CloudVpcIntegration", "EpochSeconds", "Int", "String"},
		},
	}

	for caseName, tc := range cases {
		t.Logf("case name: %s", caseName)

		testConfig := &config.PackageConfig{
			Types:     tc.Types,
			Mutations: tc.Mutations,
		}

		results, err := ExpandTypes(s, testConfig)
		if tc.ExpectErr {
			require.NotNil(t, err)
			require.Equal(t, err.Error(), tc.ExpectReason)
		} else {
			require.Nil(t, err)
		}

		names := []string{}
		for _, r := range *results {
			names = append(names, r.Name)
		}

		sort.Strings(names)
		sort.Strings(tc.ExpectedNames)

		assert.Equal(t, tc.ExpectedNames, names)
	}
}

// unresolvedSchema has the mutation fields and the query path of the packages below, and
// leaves out the types some of them need.
func unresolvedSchema() *Schema {
	scalar := func(name string) TypeRef { return TypeRef{Kind: KindScalar, Name: name} }
	obj := func(name string) TypeRef { return TypeRef{Kind: KindObject, Name: name} }
	input := func(name string) TypeRef { return TypeRef{Kind: KindInputObject, Name: name} }
	nonNull := func(r TypeRef) TypeRef { return TypeRef{Kind: KindNonNull, OfType: &r} }

	return &Schema{
		MutationType: &Type{Name: "RootMutationType", Kind: KindObject, Fields: []Field{
			{Name: "widgetCreate", Type: obj("WidgetResult"), Args: []Field{{Name: "widget", Type: nonNull(input("WidgetInput"))}}},
			// The result and the input types are not in the schema.
			{Name: "gadgetCreate", Type: obj("GadgetResult"), Args: []Field{{Name: "gadget", Type: nonNull(input("GadgetInput"))}}},
			// A name that only starts with a configured one.
			{Name: "gadgetCreateKpi", Type: obj("GadgetKpi")},
		}},
		Types: []*Type{
			{Name: "RootQueryType", Kind: KindObject, Fields: []Field{{Name: "actor", Type: obj("Actor")}}},
			{Name: "Actor", Kind: KindObject, Fields: []Field{{Name: "widgets", Type: scalar("String")}}},
			{Name: "WidgetResult", Kind: KindObject, Fields: []Field{{Name: "id", Type: scalar("ID")}}},
			{Name: "WidgetInput", Kind: KindInputObject},
			{Name: "ID", Kind: KindScalar},
			{Name: "String", Kind: KindScalar},
		},
	}
}

func unresolvedPackage() *config.PackageConfig {
	return &config.PackageConfig{
		Name:      "demo",
		Mutations: []config.MutationConfig{{Name: "widgetCreate"}, {Name: "gadgetCreate"}},
		Queries: []config.Query{
			{Path: []string{"actor"}, Endpoints: []config.EndpointConfig{{Name: "widgets"}}},
			{Path: []string{"actor", "account", "gone"}, Endpoints: []config.EndpointConfig{{Name: "records", MethodName: "ListRecords"}}},
		},
	}
}

func TestUnresolvedOperations(t *testing.T) {
	t.Parallel()

	got := UnresolvedOperations(unresolvedSchema(), unresolvedPackage())

	if assert.Len(t, got, 2) {
		assert.Equal(t, UnresolvedOperation{
			Kind: "mutation", Name: "gadgetCreate", MethodName: "GadgetCreate", ContextMethodName: "GadgetCreateWithContext",
			Missing: []string{"GadgetResult", "GadgetInput"},
		}, got[0])
		assert.Equal(t, "mutation:gadgetCreate", got[0].Key())

		assert.Equal(t, UnresolvedOperation{
			Kind: "endpoint", Name: "records", MethodName: "ListRecords", ContextMethodName: "ListRecordsWithContext",
			Missing: []string{"path actor.account.gone"},
		}, got[1])
	}
}

func TestUnresolvedOperations_KeepExistingIsLeftOut(t *testing.T) {
	t.Parallel()

	pkg := unresolvedPackage()
	pkg.Mutations[1].KeepExisting = true
	pkg.Queries[1].Endpoints[0].KeepExisting = true

	assert.Empty(t, UnresolvedOperations(unresolvedSchema(), pkg))
}

// logged runs fn and returns the messages of each level it logged.
func logged(fn func()) map[log.Level][]string {
	hook := test.NewGlobal()
	defer hook.Reset()

	level := log.GetLevel()
	log.SetLevel(log.DebugLevel)

	defer log.SetLevel(level)

	fn()

	out := map[log.Level][]string{}
	for _, e := range hook.AllEntries() {
		out[e.Level] = append(out[e.Level], e.Message)
	}

	return out
}

func TestExpandTypes_UnresolvedOperationOfTheExistingCodeIsAWarning(t *testing.T) {
	// Not parallel: it reads what the global logger wrote.
	pkg := unresolvedPackage()
	pkg.KeptOperations = []string{"mutation:gadgetCreate"}

	out := logged(func() {
		_, err := ExpandTypes(unresolvedSchema(), pkg)
		assert.NoError(t, err)
	})

	assert.NotEmpty(t, out[log.WarnLevel])
	assert.Contains(t, out[log.WarnLevel][0], "kept as it is")

	for _, m := range out[log.ErrorLevel] {
		assert.NotContains(t, m, "gadget")
		assert.NotContains(t, m, "Gadget")
	}
}

func TestExpandTypes_UnresolvedNewOperationIsAnError(t *testing.T) {
	// Not parallel: it reads what the global logger wrote.
	out := logged(func() {
		_, err := ExpandTypes(unresolvedSchema(), unresolvedPackage())
		assert.NoError(t, err)
	})

	if assert.NotEmpty(t, out[log.ErrorLevel]) {
		assert.Contains(t, out[log.ErrorLevel][0], "GadgetResult")
	}
}

func TestExpandTypes_MutationThePackageDoesNotGenerateIsAWarning(t *testing.T) {
	// Not parallel: it reads what the global logger wrote.
	pkg := unresolvedPackage()
	pkg.Mutations = []config.MutationConfig{{Name: "widgetCreate"}, {Name: "gadgetCreate"}}

	out := logged(func() {
		_, err := ExpandTypes(unresolvedSchema(), pkg)
		assert.NoError(t, err)
	})

	// gadgetCreateKpi only starts with a configured name: its missing type is no error.
	for _, m := range out[log.ErrorLevel] {
		assert.NotContains(t, m, "GadgetKpi")
	}

	found := false

	for _, m := range out[log.WarnLevel] {
		if strings.Contains(m, "GadgetKpi") {
			found = true
		}
	}

	assert.True(t, found, "a warning names the type of the mutation the package does not generate")
}
