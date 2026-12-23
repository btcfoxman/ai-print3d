"""Find a removable plinth on an upright mesh. Never take a cut height from the LLM."""
import numpy as np
import trimesh as tm


class UncertainBase(ValueError):
    pass


def section(mesh, height):
    # Orient each segment along the boundary using the surface normal. The
    # signed shoelace sum handles separate feet and internal cavities.
    lines, faces = tm.intersections.mesh_plane(mesh, [0, 0, 1], [0, 0, height], return_faces=True)
    if not len(lines):
        return np.zeros(2), 0.0
    a, b = lines[:, 0, :2], lines[:, 1, :2]
    normals = mesh.face_normals[faces]
    sense = np.sign(normals[:, 0] * (b[:, 1]-a[:, 1]) - normals[:, 1] * (b[:, 0]-a[:, 0]))
    return np.ptp(lines[:, :, :2].reshape(-1, 2), axis=0), abs(sense @ (a[:, 0]*b[:, 1]-a[:, 1]*b[:, 0])) / 2


def measure(mesh):
    """Return a bounded physical boundary and features for the AI's material decision."""
    width, depth, height = mesh.extents
    if min(width, depth, height) <= 0 or not mesh.is_volume:
        raise UncertainBase("open mesh")
    low = mesh.bounds[0, 2]
    span, area = section(mesh, low + height * .01)
    info = {"bottom_span_over_height": (span / height).round(3).tolist(),
            "bottom_area_over_height_squared": round(float(area / height**2), 4)}
    # A broad, stable footprint must terminate in a pronounced upward ledge.
    # A narrow or split footing without such a ledge can be kept intact.
    nz = mesh.face_normals[:, 2]
    z = (mesh.triangles_center[:, 2] - low) / height
    top = (nz > .94) & (z > .005) & (z < .35)
    weights = mesh.area_faces[top] * nz[top]
    levels = z[top]
    hist, _ = np.histogram(levels, bins=400, range=(0, 1), weights=weights)
    peak = int(np.argmax(np.convolve(hist, np.ones(3), mode="same")))
    if area < .04 * height**2 and weights.sum() < .04 * height**2:
        return None, dict(info, evidence="narrow_contacts")
    if (span[0] < max(width*.55, height*.28) or span[1] < max(depth*.55, height*.145)
            or area < .57 * np.prod(span) or not .02 <= peak/400 <= .25):
        raise UncertainBase("unclear footprint")
    near = np.abs(levels - (peak+.5)/400) <= .004
    if weights[near].sum() < area * .50:
        raise UncertainBase("no distinct planar ledge")
    boundary = float(np.average(levels[near], weights=weights[near]))
    mid_span, mid = section(mesh, low + height * boundary * .55)
    # Clear small tessellation noise, then require a sharp decrease that persists.
    cut = boundary + .001
    above_span, above = section(mesh, low + height * cut)
    _, later = section(mesh, low + height * (cut + .01))
    if (not np.allclose(mid_span, span, rtol=.12) or not .82 < mid/area < 1.18
            or not 0 < above/area < .43 or not 0 < later/area < .48
            or np.any(above_span > span * .98)):
        raise UncertainBase("ambiguous body contact")
    return cut * 100, dict(info, evidence="flat_wide_ledge", area_ratio_above=round(float(above/area), 3),
                           ledge_fraction=round(boundary, 4))


def accepted_cut(boundary, decision):
    if boundary is None and decision == "absent":
        return 0
    if boundary is not None and decision == "remove":
        return boundary
    raise UncertainBase("geometry and AI did not agree")
