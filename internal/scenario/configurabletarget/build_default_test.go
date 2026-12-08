//go:build !integration

package configurabletarget_test

// integrationBuild reports that this test binary is the integration tier,
// which must run V1's scenarios on the PostgreSQL target as well.
const integrationBuild = false
