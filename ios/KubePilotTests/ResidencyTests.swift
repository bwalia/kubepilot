import XCTest
@testable import KubePilot

final class ResidencyTests: XCTestCase {
    private func offline() throws -> ResidencyReport {
        try JSONDecoder.kubePilot.decode(ResidencyReport.self, from: Data(DemoFixtures.residencyJSON.utf8))
    }

    func testDecodesOfflineFixture() throws {
        let r = try offline()
        XCTAssertEqual(r.nodes.count, 3)
        XCTAssertEqual(r.workloads.count, 4)
        XCTAssertEqual(r.pods.count, 5)
        XCTAssertEqual(r.volumes.count, 2)
        XCTAssertEqual(r.policies["payments"], ["GB"])
        XCTAssertEqual(r.nodes[0].countrySource, .inferred)
    }

    func testOfflineFixtureIsServedForResidencyPath() throws {
        let data = try XCTUnwrap(DemoFixtures.data(forAPIPath: "/clusters/residency"))
        XCTAssertNoThrow(try JSONDecoder.kubePilot.decode(ResidencyReport.self, from: data))
    }

    func testSummaryCounts() throws {
        let r = try offline()
        XCTAssertEqual(r.countries, ["GB"])
        XCTAssertEqual(r.regions, ["eu-west-2"])
        XCTAssertEqual(r.nodesWithoutCountry, 0)
        XCTAssertEqual(r.disksWithoutCountry, 1, "the NFS archive share has no location")
        XCTAssertEqual(r.appsOutsidePolicy, 0)
        XCTAssertEqual(r.appsUnverified, 1)
    }

    func testMatrixCellsAndJoins() throws {
        let r = try offline()
        let checkout = try XCTUnwrap(r.workloads.first { $0.name == "checkout-api" })
        XCTAssertEqual(r.podCountriesByWorkload[checkout.id], ["GB": 2])
        XCTAssertEqual(r.pods(of: checkout).count, 2)
        XCTAssertEqual(r.volumes(of: checkout).map(\.claim), ["receipts-archive"])
        XCTAssertEqual(checkout.unknownVolumes, 1)
        XCTAssertEqual(checkout.status, .unverified)

        // An unplaced pod is not a matrix cell.
        let metrics = try XCTUnwrap(r.workloads.first { $0.name == "metrics-server" })
        XCTAssertNil(r.podCountriesByWorkload[metrics.id])
        XCTAssertEqual(metrics.nodes, [], "null lists decode as empty")
    }

    func testPolicyChecks() throws {
        let redis = try XCTUnwrap(offline().workloads.first { $0.name == "redis-cart" })
        XCTAssertFalse(redis.isOutsidePolicy("GB"))
        XCTAssertTrue(redis.isOutsidePolicy("IE"))
        let coredns = try XCTUnwrap(offline().workloads.first { $0.name == "coredns" })
        XCTAssertFalse(coredns.isOutsidePolicy("IE"), "no policy means nothing is outside it")
    }

    /// The shape the real server sends for an unlabelled on-prem cluster: no
    /// region, no country, null lists, no policies key contents.
    func testDecodesSparseServerResponse() throws {
        let json = """
        {"nodes":[{"node":"debian001","ready":true,"control_plane":false,"provider":"k3s","country_source":"unknown","instance_type":"k3s","pod_count":1}],
         "workloads":[{"namespace":"acc","kind":"Deployment","name":"api","pods":1,"nodes":["debian001"],"zones":null,"regions":null,"countries":null,"volume_countries":null,"volumes":0,"unknown_volumes":0,"status":"no_policy"}],
         "pods":[{"name":"api-1","namespace":"acc","owner_kind":"Deployment","owner_name":"api","phase":"Running","node":"debian001","status":"no_policy"}],
         "volumes":[{"namespace":"acc","claim":"data","volume":"pvc-1","storage_class":"local-path","driver":"local","capacity":"1Gi","node":"debian001","country_source":"unknown","basis":"pinned to node debian001","used_by":["Deployment/api"],"status":"no_policy"}],
         "policies":{}}
        """
        let r = try JSONDecoder.kubePilot.decode(ResidencyReport.self, from: Data(json.utf8))
        XCTAssertEqual(r.countries, [])
        XCTAssertEqual(r.nodesWithoutCountry, 1)
        XCTAssertEqual(r.disksWithoutCountry, 1)
        XCTAssertEqual(r.podCountriesByWorkload["acc/Deployment/api"], ["": 1], "placed with no country is the Unknown column")
        XCTAssertEqual(r.volumes[0].locationText, "debian001")
    }

    func testOlderServerWithoutVolumes() throws {
        let json = #"{"nodes":[],"workloads":[{"namespace":"a","kind":"Pod","name":"p","pods":1,"nodes":null,"zones":null,"regions":null,"countries":null,"status":"no_policy"}],"pods":[],"policies":{}}"#
        let r = try JSONDecoder.kubePilot.decode(ResidencyReport.self, from: Data(json.utf8))
        XCTAssertEqual(r.volumes.count, 0)
        XCTAssertEqual(r.workloads[0].volumes, 0)
    }

    func testUnknownStatusDoesNotFailDecoding() throws {
        let json = #"{"name":"p","namespace":"a","phase":"Running","status":"quarantined"}"#
        let pod = try JSONDecoder.kubePilot.decode(ResidencyPod.self, from: Data(json.utf8))
        XCTAssertEqual(pod.status, .unknown)
    }

    func testCountryDisplay() {
        XCTAssertEqual(CountryDisplay.flag("GB"), "🇬🇧")
        XCTAssertEqual(CountryDisplay.flag("ie"), "🇮🇪")
        XCTAssertEqual(CountryDisplay.flag(nil), "🏳️")
        XCTAssertEqual(CountryDisplay.flag("G1"), "🏳️", "non-letters must not underflow")
        XCTAssertEqual(CountryDisplay.short(""), "🏳️ Unknown")
        XCTAssertEqual(CountryDisplay.name(nil), "Unknown")
    }
}
