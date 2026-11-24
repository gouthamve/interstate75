// Corner joining plate for two HUB75 panels.
// Sits flat on the back at the end of the seam and takes four screws: the
// corner hole of each panel, and the pair of holes close to the seam a
// little further in. All sizes in mm.
//
//   openscad -o hardware/corner_connector.stl hardware/corner_connector.scad

corner_across = 75;     // corner hole to corner hole, across the seam
corner_edge   = 10;     // corner holes to the panels' outer edge
inner_across  = 23.5;   // inner hole to inner hole, across the seam
inner_edge    = 36;     // inner holes to the panels' outer edge
inner_shift   = 0;      // sideways offset of the inner pair from the middle
                        // of the corner pair (0 = both pairs centred)

hole      = 4.5;   // hole diameter (4.5 = M4 clearance; screws measure 3.8)
margin    = 6;     // hole centre to plate edge (keep below corner_edge)
thickness = 3;

$fn = 96;

drop = inner_edge - corner_edge;
holes = [
    [-corner_across / 2, 0],
    [ corner_across / 2, 0],
    [inner_shift - inner_across / 2, -drop],
    [inner_shift + inner_across / 2, -drop],
];

difference() {
    linear_extrude(thickness)
        hull()
            for (p = holes) translate(p) circle(r = margin);

    for (p = holes)
        translate([p[0], p[1], -1]) cylinder(d = hole, h = thickness + 2);
}
